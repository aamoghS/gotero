package zotero

import "testing"

func TestKeyInfoNeedsAKey(t *testing.T) {
	c, err := New(Library{Type: UserLibrary, ID: "1"}, "", WithBaseURL("http://127.0.0.1:1"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := c.KeyInfo(t.Context(), ""); err == nil {
		t.Fatal("want an error when there is no key")
	}
}
