package providers

import (
	"sync"
	"time"

	"github.com/gorilla/websocket"
)

const reviewSocketIdleTimeout = 30 * time.Second

// Each worker turn can retain one review connection. Review request state
// stays with the review turn, so only the transport is handed to the next one.
type responsesReviewSocket struct {
	mutex  sync.Mutex
	idle   *idleReviewConnection
	closed bool
}

type idleReviewConnection struct {
	client     *HTTPClient
	owner      responsesConnectionOwner
	connection *websocket.Conn
	expires    time.Time
	timer      *time.Timer
}

func (slot *responsesReviewSocket) take(client *HTTPClient, owner responsesConnectionOwner) *websocket.Conn {
	slot.mutex.Lock()
	defer slot.mutex.Unlock()

	idle := slot.idle
	if idle == nil {
		return nil
	}
	if idle.client != client || idle.owner != owner || !time.Now().Before(idle.expires) {
		slot.closeIdle()
		return nil
	}
	idle.timer.Stop()
	slot.idle = nil
	return idle.connection
}

func (slot *responsesReviewSocket) park(client *HTTPClient, owner responsesConnectionOwner, connection *websocket.Conn) {
	slot.mutex.Lock()
	defer slot.mutex.Unlock()

	if slot.closed {
		_ = connection.Close()
		return
	}
	slot.closeIdle()
	idle := &idleReviewConnection{
		client: client, owner: owner, connection: connection, expires: time.Now().Add(reviewSocketIdleTimeout),
	}
	idle.timer = time.AfterFunc(reviewSocketIdleTimeout, func() {
		slot.mutex.Lock()
		defer slot.mutex.Unlock()
		if slot.idle == idle {
			slot.closeIdle()
		}
	})
	slot.idle = idle
}

func (slot *responsesReviewSocket) close() {
	slot.mutex.Lock()
	defer slot.mutex.Unlock()
	slot.closed = true
	slot.closeIdle()
}

// Call while holding the slot's mutex.
func (slot *responsesReviewSocket) closeIdle() {
	if slot.idle != nil {
		slot.idle.timer.Stop()
		_ = slot.idle.connection.Close()
		slot.idle = nil
	}
}
