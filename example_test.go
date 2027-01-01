package gotero_test

import (
	"context"
	"fmt"
	"log"
	"net/http"
	"net/http/httptest"

	"github.com/aamoghS/gotero/v3"
)

func Example() {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Total-Results", "1")
		fmt.Fprint(w, `[{"key":"ABCD2345","version":1,"data":{"key":"ABCD2345","version":1,"itemType":"book","title":"The Left Hand of Darkness"}}]`)
	}))
	defer srv.Close()

	c, err := gotero.New(gotero.Library{Type: gotero.UserLibrary, ID: "12345"}, "api-key", gotero.WithBaseURL(srv.URL))
	if err != nil {
		log.Fatal(err)
	}
	page, err := c.Top(&gotero.Params{Limit: 10}).Page(context.Background())
	if err != nil {
		log.Fatal(err)
	}
	fmt.Println(page.Items[0].Data.Title)
	// Output:
	// The Left Hand of Darkness
}

func ExampleNew() {
	c, err := gotero.New(gotero.Library{Type: gotero.GroupLibrary, ID: "123456"}, "api-key")
	if err != nil {
		log.Fatal(err)
	}
	fmt.Printf("%T\n", c)
	// Output:
	// *zotero.Client
}

func ExampleClient_Top() {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Total-Results", "2")
		fmt.Fprint(w, `[
			{"key":"AAAA0001","version":1,"data":{"key":"AAAA0001","itemType":"journalArticle","title":"Ocean warming"}},
			{"key":"BBBB0002","version":1,"data":{"key":"BBBB0002","itemType":"book","title":"Tide pools"}}
		]`)
	}))
	defer srv.Close()

	c, err := gotero.New(gotero.Library{Type: gotero.UserLibrary, ID: "12345"}, "api-key", gotero.WithBaseURL(srv.URL))
	if err != nil {
		log.Fatal(err)
	}
	for item, err := range c.Top(&gotero.Params{Tag: []string{"to-read"}}).All(context.Background()) {
		if err != nil {
			log.Fatal(err)
		}
		fmt.Println(item.Data.Title)
	}
	// Output:
	// Ocean warming
	// Tide pools
}
