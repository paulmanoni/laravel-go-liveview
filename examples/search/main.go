// Command search filters a list as you type, with bound inputs:
// go run ./examples/search
package main

import (
	"context"
	"embed"
	"fmt"
	"io/fs"
	"log"
	"net/http"
	"slices"
	"strings"

	live "github.com/paulmanoni/laravel-go-liveview"
)

//go:embed views
var views embed.FS

type User struct {
	ID     int
	Name   string
	Active bool
}

var users = func() []User {
	var out []User
	for i, n := range []string{"ada", "alan", "barbara", "dennis", "edsger", "grace", "ken", "linus", "margaret", "rob"} {
		out = append(out, User{ID: i + 1, Name: n, Active: i%2 == 0})
	}
	return out
}()

// Search's bound fields are tagged live:"client": the browser may write them.
type Search struct {
	Query      string `live:"client"`
	ActiveOnly bool   `live:"client"`
	Sort       string `live:"client"`
}

func (s *Search) Title() string { return "Search" }

func (s *Search) Results() []User {
	var out []User
	for _, u := range users {
		if strings.Contains(u.Name, strings.ToLower(s.Query)) && (!s.ActiveOnly || u.Active) {
			out = append(out, u)
		}
	}
	if s.Sort == "id" {
		slices.Reverse(out)
	}
	return out
}

func (s *Search) Reset(ctx context.Context) error {
	*s = Search{Sort: "name"}
	return nil
}

func main() {
	sub, _ := fs.Sub(views, "views")
	lv, err := live.New(live.Config{Templates: sub})
	if err != nil {
		log.Fatal(err)
	}
	mux := http.NewServeMux()
	mux.Handle("/", lv.Page(live.Proto(&Search{Sort: "name"})))
	mux.Handle("/_live/", lv.Runtime())
	fmt.Println("listening on http://localhost:8083")
	log.Fatal(http.ListenAndServe(":8083", mux))
}
