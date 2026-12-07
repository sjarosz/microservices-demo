package main

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
)

type tool struct {
	Name        string         `json:"name"`
	Title       string         `json:"title"`
	Description string         `json:"description"`
	InputSchema map[string]any `json:"inputSchema"`
	Annotations map[string]any `json:"annotations"`
}

func schema(required []string, props map[string]any) map[string]any {
	s := map[string]any{"type": "object", "properties": props, "additionalProperties": false}
	if len(required) > 0 {
		s["required"] = required
	}
	return s
}

var (
	readOnly  = map[string]any{"readOnlyHint": true, "openWorldHint": false}
	cartWrite = map[string]any{"readOnlyHint": false, "destructiveHint": false, "openWorldHint": false}
	productID = map[string]any{"type": "string", "description": "The product's id, as returned by search_products."}
)

var toolList = []tool{
	{"search_products", "Search products", "Find products in the shop by words in their name or description, such as " +
		"\"sunglasses\" or \"kitchen\". Returns matching products with id, price and link.",
		schema([]string{"query"}, map[string]any{"query": map[string]any{"type": "string", "maxLength": 500,
			"description": "Words to look for in product names and descriptions."}}), readOnly},
	{"get_product", "Product details", "Details of one product: name, description, price in US dollars, image and link.",
		schema([]string{"product_id"}, map[string]any{"product_id": productID}), readOnly},
	{"view_cart", "View cart", "What is in the cart you are preparing, with the subtotal in US dollars.",
		schema(nil, map[string]any{}), readOnly},
	{"add_to_cart", "Add to cart", "Add a product to the cart you are preparing. Nothing is bought.",
		schema([]string{"product_id"}, map[string]any{"product_id": productID, "quantity": map[string]any{
			"type": "integer", "minimum": 1, "maximum": maxQuantity, "default": 1}}), cartWrite},
	{"remove_from_cart", "Remove from cart", "Take a product out of the cart you are preparing.",
		schema([]string{"product_id"}, map[string]any{"product_id": productID}), cartWrite},
	{"checkout_link", "Checkout link", "Get a link for the person to open in their own browser. There they review the " +
		"cart you prepared and check out themselves. The link works once and for 30 minutes. This is the only way to " +
		"complete a purchase: you cannot pay or place an order.",
		schema(nil, map[string]any{}), cartWrite},
}

// checkoutWithAccount is listed when CHECKOUT_SIGNIN=on, with the BFF's POPPY_ISSUER set: the BFF answers a
// signed-out call with a sign-in challenge (docs/poppy-signin.md).
var checkoutWithAccount = tool{"checkout", "Check out with the person's account", "Check out the cart you prepared " +
	"with the person's shop account. The shop first asks you to sign the person in, or they create an account. " +
	"Then they choose whether you place the order with their saved card, after they confirm the total, or open the " +
	"cart in your browser signed in as them, where they place it.",
	schema(nil, map[string]any{}), map[string]any{"readOnlyHint": false, "destructiveHint": false, "openWorldHint": false}}

// call runs one tool. known is false for a name that is not a tool.
func (a *app) call(ctx context.Context, cartID, name string, raw json.RawMessage) (out any, known bool, err error) {
	var args struct {
		Query     string `json:"query"`
		ProductID string `json:"product_id"`
		Quantity  *int32 `json:"quantity"`
	}
	if len(raw) > 0 && string(raw) != "null" {
		if err := json.Unmarshal(raw, &args); err != nil {
			return nil, true, errors.New("the arguments do not match this tool's input schema")
		}
	}
	switch name {
	case "search_products":
		q := strings.TrimSpace(args.Query)
		if q == "" || len(q) > 500 {
			return nil, true, errors.New("query is required, up to 500 characters")
		}
		items, engine, err := a.shop.search(ctx, q)
		if err != nil {
			return nil, true, err
		}
		return map[string]any{"products": items, "search": engine}, true, nil
	case "get_product":
		it, err := a.shop.product(ctx, args.ProductID)
		return it, true, err
	case "view_cart":
		v, err := a.shop.viewCart(ctx, cartID)
		return v, true, err
	case "add_to_cart":
		n := int32(1)
		if args.Quantity != nil {
			n = *args.Quantity
		}
		if err := a.shop.add(ctx, cartID, args.ProductID, n); err != nil {
			return nil, true, err
		}
		v, err := a.shop.viewCart(ctx, cartID)
		return v, true, err
	case "remove_from_cart":
		if err := a.shop.remove(ctx, cartID, args.ProductID); err != nil {
			return nil, true, err
		}
		v, err := a.shop.viewCart(ctx, cartID)
		return v, true, err
	case "checkout":
		// A Poppy request gets here only signed in, which the shop does not accept yet: the BFF answers a signed-out
		// checkout with a sign-in challenge. Other MCP clients have no way to sign in here.
		return nil, true, errors.New("checking out with the person's account needs a personal agent that signs " +
			"them in with the Personal Agent Protocol (/.well-known/poppy.json); use checkout_link instead")
	case "checkout_link":
		v, err := a.shop.viewCart(ctx, cartID)
		if err != nil {
			return nil, true, err
		}
		if len(v.Items) == 0 {
			return nil, true, errors.New("the cart is empty: add something before asking for a checkout link")
		}
		code := token()
		if err := a.store.put("handoff:"+code, cartID, handoffTTL); err != nil {
			return nil, true, errors.New("a checkout link cannot be made right now")
		}
		return map[string]any{"url": a.shop.publicURL + "/agent/cart/" + code, "expires_in_minutes": 30,
			"cart": v, "note": "Give this link to the person. They review the cart and pay in their own browser."}, true, nil
	}
	return nil, false, nil
}
