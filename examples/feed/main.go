// Command feed is a live.Stream: the browser keeps the posts, the
// session keeps none of them. go run ./examples/feed
package main

import (
	"context"
	"embed"
	"fmt"
	"io/fs"
	"log"
	"net/http"

	live "github.com/paulmanoni/laravel-go-liveview"
)

//go:embed views
var views embed.FS

type Post struct {
	ID   int
	Text string
}

type Feed struct {
	Posts live.Stream[Post]
	Next  int
}

func (f *Feed) Title() string { return "Feed" }

func (f *Feed) Mount() {
	f.Posts.Limit(50)
	for f.Next < 3 {
		f.Next++
		f.Posts.Append(Post{ID: f.Next, Text: fmt.Sprint("post ", f.Next)})
	}
}

func (f *Feed) Post(ctx context.Context, in struct{ Text string }) error {
	if in.Text == "" {
		return live.Errorf("write something first")
	}
	f.Next++
	f.Posts.Prepend(Post{ID: f.Next, Text: in.Text})
	return nil
}

func (f *Feed) Remove(ctx context.Context, id int) error {
	f.Posts.Delete(fmt.Sprint("post-", id))
	return nil
}

func main() {
	sub, _ := fs.Sub(views, "views")
	lv, err := live.New(live.Config{Templates: sub})
	if err != nil {
		log.Fatal(err)
	}
	mux := http.NewServeMux()
	mux.Handle("/", lv.Page(func() any { return &Feed{} }))
	mux.Handle("/_live/", lv.Runtime())
	log.Println("listening on http://localhost:8083")
	log.Fatal(http.ListenAndServe(":8083", mux))
}
