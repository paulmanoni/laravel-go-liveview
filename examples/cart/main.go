// Command cart shows live components: each line keeps its own quantity
// and re-renders alone. go run ./examples/cart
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

type Product struct {
	ID    int
	Name  string
	Cents int
}

// CartItem is a live component: Qty is its own state, Item a prop.
type CartItem struct {
	live.LiveComponent
	Item     Product `live:",required"`
	Qty      int
	Children live.Node
}

var _ = live.Register[CartItem]()

func (c *CartItem) Mount(ctx context.Context) error { c.Qty = 1; return nil }

func (c *CartItem) Total() string { return money(c.Item.Cents * c.Qty) }

func (c *CartItem) Inc(ctx context.Context) error { c.Qty++; return nil }

// Remove tells the page, which owns the list.
func (c *CartItem) Remove(ctx context.Context) error {
	return live.Emit(ctx, "removed", c.Item.ID)
}

func (c *CartItem) Dec(ctx context.Context) error {
	if c.Qty > 0 {
		c.Qty--
	}
	return nil
}

type Cart struct {
	Items []Product
	next  int
}

func (c *Cart) Title() string { return "Cart" }

func (c *Cart) Add(ctx context.Context) error {
	c.next++
	c.Items = append(c.Items, Product{ID: 100 + c.next, Name: fmt.Sprintf("Extra %d", c.next), Cents: 250})
	return nil
}

func (c *Cart) Remove(ctx context.Context, id int) error {
	for i, it := range c.Items {
		if it.ID == id {
			c.Items = append(c.Items[:i], c.Items[i+1:]...)
			break
		}
	}
	return nil
}

func money(cents int) string { return fmt.Sprintf("$%d.%02d", cents/100, cents%100) }

func main() {
	sub, _ := fs.Sub(views, "views")
	lv, err := live.New(live.Config{Templates: sub})
	if err != nil {
		log.Fatal(err)
	}
	mux := http.NewServeMux()
	mux.Handle("/", lv.Page(func() any {
		return &Cart{Items: []Product{{1, "Pen", 150}, {2, "Ink", 900}, {3, "Paper", 500}}}
	}))
	mux.Handle("/_live/", lv.Runtime())
	log.Println("listening on http://localhost:8080")
	log.Fatal(http.ListenAndServe(":8080", mux))
}
