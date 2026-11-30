package gitforge

import (
	"context"
	"errors"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/lklehnert/zentrale/domain"
)

var repositoryName = regexp.MustCompile(`^[A-Za-z0-9_.-]{1,100}$`)

func (service *Service) RefreshRepositories(connectionID string) error {
	unlock := service.gates.Lock(connectionID)
	defer unlock()

	if _, err := service.account(connectionID); err != nil {
		return err
	}

	service.cache.Delete(connectionID)

	return nil
}

func (service *Service) Repositories(
	ctx context.Context,
	connectionID, search string,
	offset int,
) (domain.GitRepositoryPage, error) {
	unlock := service.gates.Lock(connectionID)
	defer unlock()

	value, err := service.authenticated(ctx, connectionID)
	if err != nil {
		return domain.GitRepositoryPage{}, err
	}

	if offset < 0 {
		return domain.GitRepositoryPage{}, errors.New("negative repository offset")
	}

	rawCache, found := service.cache.Load(connectionID)
	cache, _ := rawCache.(repositoryCache)
	if !found || service.Now().Sub(cache.At) > 5*time.Minute {
		items, err := service.Client.repositories(ctx, value)
		if err != nil {
			return domain.GitRepositoryPage{}, err
		}

		cache = repositoryCache{At: service.Now(), Repositories: items}
		service.cache.Store(connectionID, cache)
	}

	items := []domain.GitRepository{}
	search = strings.ToLower(strings.TrimSpace(search))

	for _, repository := range cache.Repositories {
		if repository.CanManageDeployKeys && strings.Contains(strings.ToLower(repository.FullName), search) {
			items = append(items, repository)
		}
	}

	start := min(offset, len(items))
	end := min(start+50, len(items))

	return domain.GitRepositoryPage{Items: items[start:end], HasMore: end < len(items), NextOffset: end}, nil
}

func (service *Service) Namespaces(ctx context.Context, connectionID string) ([]domain.GitNamespace, error) {
	unlock, err := service.gates.LockContext(ctx, connectionID)
	if err != nil {
		return nil, err
	}
	defer unlock()

	value, err := service.authenticated(ctx, connectionID)
	if err != nil {
		return nil, err
	}

	return service.Client.namespaces(ctx, value)
}

func (service *Service) CreateRepository(ctx context.Context, input domain.GitRepositoryInput) (domain.GitRepository, error) {
	unlock, err := service.gates.LockContext(ctx, input.ConnectionID)
	if err != nil {
		return domain.GitRepository{}, err
	}
	defer unlock()

	input.Name = strings.TrimSpace(input.Name)

	if !repositoryName.MatchString(input.Name) || input.Name == "." || input.Name == ".." {
		return domain.GitRepository{}, errors.New("repository name must contain 1–100 letters, digits, dots, underscores or hyphens")
	}

	if input.NamespaceID == "" {
		return domain.GitRepository{}, errors.New("select an owner or organization")
	}

	value, err := service.authenticated(ctx, input.ConnectionID)
	if err != nil {
		return domain.GitRepository{}, err
	}

	// Resolve the namespace from the current account, rather than trusting a label
	// supplied by the browser. Organization policies are enforced by the provider.
	namespaces, err := service.Client.namespaces(ctx, value)
	if err != nil {
		return domain.GitRepository{}, err
	}

	allowed := false

	for _, namespace := range namespaces {
		if namespace.ID == input.NamespaceID {
			allowed = true
			break
		}
	}

	if !allowed {
		return domain.GitRepository{}, errors.New("selected repository owner is not available to this account")
	}

	repository, err := service.Client.createRepository(ctx, value, input)
	if err == nil {
		service.cache.Delete(input.ConnectionID)
	}

	return repository, err
}

type deployKey struct {
	ID        int
	PublicKey string
	Writable  bool
}

func (client *Client) deployKeys(
	ctx context.Context,
	account account,
	repository domain.GitRepository,
) ([]deployKey, error) {
	path, err := repositoryPath(account.Public.Kind, repository.ID)
	if err != nil {
		return nil, err
	}

	suffix := "/keys"

	if account.Public.Kind == "gitlab" {
		suffix = "/deploy_keys"
	}

	result := []deployKey{}
	for page := 1; page <= 100; page++ {
		var rows []map[string]any
		address := client.apiRoot(account) + path + suffix + "?per_page=100&page=" + strconv.Itoa(page)
		if isForge(account.Public.Kind) {
			address += "&limit=100"
		}

		if err := client.accountRequest(ctx, account, "GET", address, nil, false, &rows); err != nil {
			return nil, err
		}

		for _, row := range rows {
			key := deployKey{ID: number(row["id"]), PublicKey: text(row["key"])}

			if account.Public.Kind != "gitlab" {
				readOnly, valid := row["read_only"].(bool)
				key.Writable = valid && !readOnly
			} else {
				key.Writable, _ = row["can_push"].(bool)
			}

			result = append(result, key)
		}

		if len(rows) == 0 || (!isForge(account.Public.Kind) && len(rows) < 100) {
			return result, nil
		}
	}

	return nil, errors.New("deploy-key catalog exceeds 10000 entries")
}

func (client *Client) createDeployKey(
	ctx context.Context,
	account account,
	repository domain.GitRepository,
	publicKey string,
) (deployKey, error) {
	path, err := repositoryPath(account.Public.Kind, repository.ID)
	if err != nil {
		return deployKey{}, err
	}

	suffix := "/keys"
	body := map[string]any{
		"title":     "Zentrale – " + repository.FullName,
		"key":       publicKey,
		"read_only": false,
	}

	if account.Public.Kind == "gitlab" {
		suffix = "/deploy_keys"
		body = map[string]any{
			"title":    "Zentrale – " + repository.FullName,
			"key":      publicKey,
			"can_push": true,
		}
	}

	var response map[string]any
	if err := client.accountRequest(ctx, account, "POST", client.apiRoot(account)+path+suffix, body, false, &response); err != nil {
		return deployKey{}, err
	}

	key := deployKey{ID: number(response["id"]), PublicKey: text(response["key"])}

	if account.Public.Kind != "gitlab" {
		readOnly, valid := response["read_only"].(bool)
		key.Writable = valid && !readOnly
	} else {
		key.Writable, _ = response["can_push"].(bool)
	}

	if key.ID <= 0 || !key.Writable || publicKeyIdentity(key.PublicKey) != publicKeyIdentity(publicKey) {
		return key, errors.New("provider did not confirm a writable deploy key; retry the repository connection")
	}

	return key, nil
}

func (client *Client) deleteDeployKey(
	ctx context.Context,
	account account,
	repository domain.GitRepository,
	keyID int,
) error {
	path, err := repositoryPath(account.Public.Kind, repository.ID)
	if err != nil {
		return err
	}

	suffix := "/keys/"

	if account.Public.Kind == "gitlab" {
		suffix = "/deploy_keys/"
	}

	return client.accountRequest(
		ctx,
		account,
		"DELETE",
		client.apiRoot(account)+path+suffix+strconv.Itoa(keyID),
		nil,
		false,
		nil,
	)
}
