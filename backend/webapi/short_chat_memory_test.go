package webapi

import (
	"net/http"
	"net/http/cookiejar"
	"testing"
)

func TestShortChatMemorySettingsArePrivateToTheSignedInAccount(t *testing.T) {
	owner := newAPIFixture(t)
	requireData(t, owner.query(t, `mutation{setup(username:"owner",password:"correct test password",commitIdentity:{name:"Owner",email:"owner@example.org"})}`, nil))
	requireData(t, owner.query(t, `mutation{saveUser(input:{username:"reader",role:"user"},password:"reader test password"){id}}`, nil))
	jar, err := cookiejar.New(nil)
	if err != nil {
		t.Fatal(err)
	}
	reader := *owner
	reader.client = &http.Client{Jar: jar}
	const query = `{shortChatMemory {enabled revision entries {id text pending}}}`
	if reply := reader.query(t, query, nil); reply["errors"] == nil {
		t.Fatal("anonymous access to private memories")
	}
	requireData(t, reader.query(t, `mutation{login(username:"reader",password:"reader test password")}`, nil))
	const update = `mutation($revision:Int!,$action:String!,$id:String,$text:String) {
		updateShortChatMemory(revision:$revision,action:$action,id:$id,text:$text) {enabled revision entries{id text pending}}
	}`
	saved := requireData(t, reader.query(t, update, map[string]any{"action": "save", "revision": 0, "text": "Prefer a short summary."}))["updateShortChatMemory"].(map[string]any)
	entries := saved["entries"].([]any)
	if saved["enabled"] != true || len(entries) != 1 {
		t.Fatal(saved)
	}
	id := entries[0].(map[string]any)["id"].(string)
	if data := requireData(t, owner.query(t, query, nil))["shortChatMemory"].(map[string]any); len(data["entries"].([]any)) != 0 {
		t.Fatal("administrator retrieved someone else's memories", data)
	}
	if reply := owner.query(t, update, map[string]any{"action": "delete", "revision": 0, "id": id}); reply["errors"] == nil {
		t.Fatal("administrator removed someone else's memory")
	}
	deleted := requireData(t, reader.query(t, update, map[string]any{"action": "delete", "revision": saved["revision"], "id": id}))["updateShortChatMemory"].(map[string]any)
	if len(deleted["entries"].([]any)) != 0 {
		t.Fatal("owner could not remove a memory", deleted)
	}
}
