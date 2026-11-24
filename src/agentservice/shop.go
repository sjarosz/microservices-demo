package main

import (
	"context"
	"errors"
	"fmt"

	pb "github.com/GoogleCloudPlatform/microservices-demo/src/agentservice/genproto"
)

// shop is what the agent tools can do. It only calls what already exists: the stock cart and product catalog
// services over their own gRPC APIs.
type shop struct {
	cart      pb.CartServiceClient
	catalog   pb.ProductCatalogServiceClient
	publicURL string
}

type item struct {
	ID          string  `json:"product_id"`
	Name        string  `json:"name"`
	Description string  `json:"description,omitempty"`
	Price       float64 `json:"price_usd"`
	URL         string  `json:"url"`
	Picture     string  `json:"image,omitempty"`
	Quantity    int32   `json:"quantity,omitempty"`
}

type cartView struct {
	Items    []item  `json:"items"`
	TotalUSD float64 `json:"subtotal_usd"`
}

const (
	maxLines    = 10 // different products in an agent's cart
	maxQuantity = 10 // of one product
)

func (s *shop) toItem(p *pb.Product) item {
	m := p.GetPriceUsd()
	return item{ID: p.GetId(), Name: p.GetName(), Description: p.GetDescription(),
		Price: float64(m.GetUnits()) + float64(m.GetNanos())/1e9, URL: s.publicURL + "/product/" + p.GetId(),
		Picture: s.publicURL + p.GetPicture()}
}

func (s *shop) product(ctx context.Context, id string) (item, error) {
	p, err := s.catalog.GetProduct(ctx, &pb.GetProductRequest{Id: id})
	if err != nil {
		return item{}, fmt.Errorf("no product with id %q", id)
	}
	return s.toItem(p), nil
}

// search is the catalog's own keyword search.
func (s *shop) search(ctx context.Context, query string) ([]item, string, error) {
	res, err := s.catalog.SearchProducts(ctx, &pb.SearchProductsRequest{Query: query})
	if err != nil {
		return nil, "", errors.New("search is unavailable right now")
	}
	items := []item{}
	for _, p := range res.GetResults() {
		items = append(items, s.toItem(p))
	}
	return items, "keyword", nil
}

func (s *shop) viewCart(ctx context.Context, cartID string) (cartView, error) {
	c, err := s.cart.GetCart(ctx, &pb.GetCartRequest{UserId: cartID})
	if err != nil {
		return cartView{}, errors.New("the cart is unavailable right now")
	}
	v := cartView{Items: []item{}}
	for _, ci := range c.GetItems() {
		it, err := s.product(ctx, ci.GetProductId())
		if err != nil {
			continue
		}
		it.Quantity, it.Description = ci.GetQuantity(), ""
		v.Items = append(v.Items, it)
		v.TotalUSD += it.Price * float64(ci.GetQuantity())
	}
	return v, nil
}

func (s *shop) add(ctx context.Context, cartID, productID string, quantity int32) error {
	if quantity < 1 || quantity > maxQuantity {
		return fmt.Errorf("quantity must be between 1 and %d", maxQuantity)
	}
	if _, err := s.product(ctx, productID); err != nil {
		return err
	}
	c, err := s.cart.GetCart(ctx, &pb.GetCartRequest{UserId: cartID})
	if err != nil {
		return errors.New("the cart is unavailable right now")
	}
	have, lines := int32(0), 0
	for _, ci := range c.GetItems() {
		lines++
		if ci.GetProductId() == productID {
			have = ci.GetQuantity()
		}
	}
	if have == 0 && lines >= maxLines {
		return fmt.Errorf("a cart prepared by an assistant holds at most %d different products", maxLines)
	}
	if have+quantity > maxQuantity {
		return fmt.Errorf("at most %d of one product; the cart already has %d", maxQuantity, have)
	}
	_, err = s.cart.AddItem(ctx, &pb.AddItemRequest{UserId: cartID,
		Item: &pb.CartItem{ProductId: productID, Quantity: quantity}})
	if err != nil {
		return errors.New("the cart is unavailable right now")
	}
	return nil
}

// remove takes one product out. The cart service can only add and empty, so the rest is put back.
func (s *shop) remove(ctx context.Context, cartID, productID string) error {
	c, err := s.cart.GetCart(ctx, &pb.GetCartRequest{UserId: cartID})
	if err != nil {
		return errors.New("the cart is unavailable right now")
	}
	found := false
	for _, ci := range c.GetItems() {
		found = found || ci.GetProductId() == productID
	}
	if !found {
		return fmt.Errorf("product %q is not in the cart", productID)
	}
	if _, err := s.cart.EmptyCart(ctx, &pb.EmptyCartRequest{UserId: cartID}); err != nil {
		return errors.New("the cart is unavailable right now")
	}
	for _, ci := range c.GetItems() {
		if ci.GetProductId() != productID {
			s.cart.AddItem(ctx, &pb.AddItemRequest{UserId: cartID, Item: ci})
		}
	}
	return nil
}

// copyCart adds everything in one cart to another: how a person takes over what an assistant prepared.
func (s *shop) copyCart(ctx context.Context, from, to string) (int, error) {
	c, err := s.cart.GetCart(ctx, &pb.GetCartRequest{UserId: from})
	if err != nil {
		return 0, err
	}
	for _, ci := range c.GetItems() {
		if _, err := s.cart.AddItem(ctx, &pb.AddItemRequest{UserId: to, Item: ci}); err != nil {
			return 0, err
		}
	}
	s.cart.EmptyCart(ctx, &pb.EmptyCartRequest{UserId: from})
	return len(c.GetItems()), nil
}
