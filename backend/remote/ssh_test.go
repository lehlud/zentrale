package remote

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"errors"
	"io"
	"net"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/lklehnert/zentrale/datastore"
	"github.com/lklehnert/zentrale/domain"
	"golang.org/x/crypto/ssh"
)

type sshFixture struct {
	listener      net.Listener
	hostKey       ssh.PublicKey
	occupancy     string
	occupancyGate <-chan struct{}
	editorSocket  string
	editorStarts  int
	executions    int
	mutex         sync.Mutex
	connections   []net.Conn
	workers       sync.WaitGroup
}

func newSSHFixture(t *testing.T, occupancy string) *sshFixture {
	t.Helper()
	_, privateKey, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}

	signer, err := ssh.NewSignerFromKey(privateKey)
	if err != nil {
		t.Fatal(err)
	}

	return newSSHFixtureWithSigners(t, occupancy, signer)
}

func newSSHFixtureWithSigners(t *testing.T, occupancy string, signers ...ssh.Signer) *sshFixture {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}

	fixture := &sshFixture{listener: listener, hostKey: signers[0].PublicKey(), occupancy: occupancy}
	configuration := &ssh.ServerConfig{
		PublicKeyCallback: func(ssh.ConnMetadata, ssh.PublicKey) (*ssh.Permissions, error) {
			return &ssh.Permissions{}, nil
		},
	}

	for _, signer := range signers {
		configuration.AddHostKey(signer)
	}

	fixture.workers.Go(func() {
		for {
			socket, err := listener.Accept()
			if err != nil {
				return
			}

			fixture.mutex.Lock()
			fixture.connections = append(fixture.connections, socket)
			fixture.mutex.Unlock()
			fixture.workers.Go(func() { fixture.serve(socket, configuration) })
		}
	})
	t.Cleanup(func() {
		_ = listener.Close()
		fixture.mutex.Lock()

		for _, connection := range fixture.connections {
			_ = connection.Close()
		}

		fixture.mutex.Unlock()
		fixture.workers.Wait()
	})

	return fixture
}

func (fixture *sshFixture) serve(socket net.Conn, configuration *ssh.ServerConfig) {
	connection, channels, requests, err := ssh.NewServerConn(socket, configuration)
	if err != nil {
		_ = socket.Close()
		return
	}
	defer connection.Close()

	go ssh.DiscardRequests(requests)

	for channelRequest := range channels {
		fixture.workers.Go(func() {
			if channelRequest.ChannelType() == "direct-tcpip" ||
				channelRequest.ChannelType() == "direct-streamlocal@openssh.com" {
				fixture.forward(channelRequest)
				return
			}

			if channelRequest.ChannelType() != "session" {
				_ = channelRequest.Reject(ssh.UnknownChannelType, "unsupported")
				return
			}

			channel, requests, err := channelRequest.Accept()
			if err != nil {
				return
			}
			defer channel.Close()

			for request := range requests {
				if request.Type == "exec" {
					fixture.mutex.Lock()
					fixture.executions++
					fixture.mutex.Unlock()
					var payload struct{ Command string }
					_ = ssh.Unmarshal(request.Payload, &payload)
					_ = request.Reply(true, nil)

					if strings.Contains(payload.Command, "ZENTRALE_EDITOR_READY ") &&
						fixture.editorSocket != "" {
						fixture.mutex.Lock()
						fixture.editorStarts++
						fixture.mutex.Unlock()
						_, _ = io.WriteString(channel, "ZENTRALE_EDITOR_READY {\"socketPath\":\""+fixture.editorSocket+"\"}\n")

						for request := range requests {
							if request.Type == "signal" {
								_ = request.Reply(true, nil)
								_, _ = channel.SendRequest("exit-status", false, ssh.Marshal(struct{ Status uint32 }{
									0,
								}))

								return
							}
						}

						return
					}

					if strings.Contains(payload.Command, "sessions=$(who)") {
						fixture.mutex.Lock()
						gate := fixture.occupancyGate
						fixture.mutex.Unlock()
						if gate != nil {
							<-gate
						}
						_, _ = io.WriteString(channel, "shell startup diagnostic\nZENTRALE_OCCUPANCY:"+strings.Join(strings.Fields(fixture.occupancy), " ")+"\n")
					} else if payload.Command == shellCommand("stream") {
						_, _ = io.WriteString(channel, "first chunk\n")
						time.Sleep(20 * time.Millisecond)
						_, _ = io.WriteString(channel, "second chunk\n")
					} else if payload.Command == shellCommand("wait") {
						for request := range requests {
							if request.Type == "signal" {
								_ = request.Reply(true, nil)
								return
							}
						}

						return
					} else {
						_, _ = io.WriteString(channel, "executed remotely")
					}

					_, _ = channel.SendRequest("exit-status", false, ssh.Marshal(struct{ Status uint32 }{0}))

					return
				}

				_ = request.Reply(false, nil)
			}
		})
	}
}

func (fixture *sshFixture) forward(request ssh.NewChannel) {
	var destination struct {
		Host       string
		Port       uint32
		Origin     string
		OriginPort uint32
	}
	if err := ssh.Unmarshal(request.ExtraData(), &destination); request.ChannelType() == "direct-tcpip" &&
		err != nil {
		_ = request.Reject(ssh.ConnectionFailed, "bad destination")
		return
	}

	network, address := "tcp", net.JoinHostPort(destination.Host, formatPort(int(destination.Port)))

	if request.ChannelType() == "direct-streamlocal@openssh.com" {
		var destination struct {
			SocketPath, Reserved string
			ReservedPort         uint32
		}
		if err := ssh.Unmarshal(request.ExtraData(), &destination); err != nil {
			_ = request.Reject(ssh.ConnectionFailed, "bad socket destination")
			return
		}

		network, address = "unix", destination.SocketPath
	}

	target, err := net.Dial(network, address)
	if err != nil {
		_ = request.Reject(ssh.ConnectionFailed, err.Error())
		return
	}
	defer target.Close()

	channel, requests, err := request.Accept()
	if err != nil {
		return
	}
	defer channel.Close()

	go ssh.DiscardRequests(requests)
	copied := make(chan struct{})
	go func() {
		_, _ = io.Copy(target, channel)
		_ = target.Close()
		close(copied)
	}()
	_, _ = io.Copy(channel, target)
	_ = channel.Close()
	<-copied
}

func formatPort(port int) string {
	return strconv.Itoa(port)
}

func (fixture *sshFixture) machine(id string, keyID int) domain.Machine {
	address := fixture.listener.Addr().(*net.TCPAddr)
	return domain.Machine{
		ID:         id,
		Name:       id,
		Host:       "127.0.0.1",
		Port:       address.Port,
		User:       "developer",
		KeyID:      keyID,
		Sandbox:    "none",
		SingleUser: true,
	}
}

func TestSSHTrustJumpHostsStreamingAndCancellation(t *testing.T) {
	store, err := datastore.Open("")
	if err != nil {
		t.Fatal(err)
	}

	t.Cleanup(func() { _ = store.Close() })
	key, err := store.GenerateSSHKey()
	if err != nil {
		t.Fatal(err)
	}

	jump := newSSHFixture(t, "developer\n")
	target := newSSHFixture(t, "developer\n")
	jumpMachine := jump.machine("jump", key.ID)
	targetMachine := target.machine("target", key.ID)
	targetMachine.Jumps = []string{"jump"}

	for _, machine := range []domain.Machine{jumpMachine, targetMachine} {
		if err := store.Save("machine", machine.ID, "", machine); err != nil {
			t.Fatal(err)
		}
	}

	connector := &Connector{Store: store, NativeSessionsForTests: true}
	if _, err := connector.Dial(context.Background(), "target"); err == nil {
		t.Fatal("untrusted host key accepted")
	} else {
		var hostError *HostKeyError
		if !errors.As(err, &hostError) || !strings.Contains(hostError.PublicKey, "ssh-ed25519") {
			t.Fatalf("host identity challenge: %v", err)
		}
	}

	for _, fixture := range []*sshFixture{jump, target} {
		if err := store.TrustSSHKey(fixture.hostKey.Marshal()); err != nil {
			t.Fatal(err)
		}
	}

	connection, err := connector.Dial(context.Background(), "target")
	if err != nil {
		t.Fatal(err)
	}
	defer connection.Close()

	updates := []string{}
	output, err := RunStreaming(
		context.Background(),
		connection,
		"stream",
		func(chunk string) { updates = append(updates, chunk) },
	)
	if err != nil || !strings.Contains(output, "second chunk") || len(updates) < 2 {
		t.Fatalf("streamed remote output: %q updates=%d error=%v", output, len(updates), err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()

	if _, err := Run(ctx, connection, "wait"); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("cancel remote command: %v", err)
	}
}

func TestSingleUserFailoverSkipsOccupiedMachine(t *testing.T) {
	store, err := datastore.Open("")
	if err != nil {
		t.Fatal(err)
	}

	t.Cleanup(func() { _ = store.Close() })
	key, err := store.GenerateSSHKey()
	if err != nil {
		t.Fatal(err)
	}

	busy := newSSHFixture(t, "developer\nother-user\n")
	available := newSSHFixture(t, "developer\n")

	var members []domain.Machine
	for index, fixture := range []*sshFixture{busy, available} {
		members = append(members, fixture.machine([]string{"busy", "available"}[index], key.ID))
		machine := fixture.machine([]string{"busy", "available"}[index], key.ID)
		if err := store.Save("machine", machine.ID, "", machine); err != nil {
			t.Fatal(err)
		}

		if err := store.TrustSSHKey(fixture.hostKey.Marshal()); err != nil {
			t.Fatal(err)
		}
	}
	offlinePort, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	offline := available.machine("offline", key.ID)
	offline.Port = offlinePort.Addr().(*net.TCPAddr).Port
	if err := offlinePort.Close(); err != nil {
		t.Fatal(err)
	}
	members = []domain.Machine{members[0], offline, members[1]}

	if err := store.Save("pool", "failover", "", domain.Pool{ID: "failover", KeyID: key.ID, MaxMachines: 2, Sandbox: SandboxDisabled, SingleUser: true, Machines: members}); err != nil {
		t.Fatal(err)
	}
	manager := NewManager(&Connector{Store: store, NativeSessionsForTests: true})
	project := domain.Project{
		ID:        "project",
		Directory: "/srv/project",
		PoolIDs:   []string{"failover"},
	}

	connection, machine, err := manager.Connect(context.Background(), project, "agent", "failover/busy", nil)
	if err != nil {
		t.Fatal(err)
	}
	defer connection.Close()

	if machine.ID != "failover/available" {
		t.Fatalf("occupied machine was selected: %s", machine.ID)
	}

	// Simulate a first machine consuming the connection budget during its
	// occupancy check. The next search should begin with the rest of the pool.
	gate := make(chan struct{})
	defer close(gate)
	busy.mutex.Lock()
	busy.occupancyGate = gate
	busy.mutex.Unlock()
	attempt, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	_, _, err = manager.Connect(attempt, project, "agent", "", nil)
	var unavailable *PoolUnavailableError
	if !errors.As(err, &unavailable) || !errors.Is(err, context.DeadlineExceeded) || unavailable.Checked != 1 {
		t.Fatalf("expected a timed-out partial pool search, got %v", err)
	}
	retry, cancelRetry := context.WithTimeout(context.Background(), time.Second)
	defer cancelRetry()
	connection, machine, err = manager.Connect(retry, project, "agent", "", nil)
	if err != nil {
		t.Fatalf("search did not resume after the slow machine: %v", err)
	}
	defer connection.Close()
	if machine.ID != "failover/available" {
		t.Fatalf("unexpected machine after resuming pool search: %s", machine.ID)
	}
}
