package zotero_test

import (
	"context"
	"fmt"
	"log"
	"net/http"
	"net/http/httptest"

	"github.com/aamoghS/gotero/v3/zotero"
)

func Example() {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Total-Results", "1")
		fmt.Fprint(w, `[{"key":"ABCD2345","version":1,"data":{"key":"ABCD2345","version":1,"itemType":"book","title":"The Left Hand of Darkness"}}]`)
	}))
	defer srv.Close()

	c, err := zotero.New(zotero.Library{Type: zotero.UserLibrary, ID: "12345"}, "api-key", zotero.WithBaseURL(srv.URL))
	if err != nil {
		log.Fatal(err)
	}
	page, err := c.Top(&zotero.Params{Limit: 10}).Page(context.Background())
	if err != nil {
		log.Fatal(err)
	}
	fmt.Println(page.Items[0].Data.Title)
	// Output:
	// The Left Hand of Darkness
}

func ExampleClient_Items() {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Total-Results", "1")
		fmt.Fprint(w, `[{"key":"ABCD2345","version":1,"data":{"key":"ABCD2345","itemType":"journalArticle","title":"Ocean warming"}}]`)
	}))
	defer srv.Close()

	c, err := zotero.New(zotero.Library{Type: zotero.GroupLibrary, ID: "123456"}, "api-key", zotero.WithBaseURL(srv.URL))
	if err != nil {
		log.Fatal(err)
	}
	items, err := c.Items(&zotero.Params{Q: "ocean"}).Collect(context.Background())
	if err != nil {
		log.Fatal(err)
	}
	fmt.Println(items[0].Key, items[0].Data.Title)
	// Output:
	// ABCD2345 Ocean warming
}
