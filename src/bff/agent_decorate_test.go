package main

import (
	"net/http/httptest"
	"strings"
	"testing"
)

// The account page's order list, as the frontend's account.html renders it: the BFF marks orders whose cart an
// assistant prepared, and only those.
func TestAssistedOrderLabel(t *testing.T) {
	page := []byte(`<!DOCTYPE html><html><head></head><body><main class="id-account-page"><table>
<tr><th>Date</th><th>Order</th><th class="id-right">Total (USD)</th><th class="id-right">Points</th></tr>
<tr><td>Dec 7, 2026</td><td>aaaaaaaa</td><td class="id-right">$19.99</td><td class="id-right">+19</td></tr>
<tr><td>Dec 6, 2026</td><td>bbbbbbbb</td><td class="id-right">$5.00</td><td class="id-right">+5</td></tr>
</table></main></body></html>`)
	c := member()
	c.Orders = []customerOrder{{ID: "aaaaaaaa-1111", Assisted: true}, {ID: "bbbbbbbb-2222"}}
	b := &BFF{assets: newPageAssets()}
	out, ok := b.decorateHTML(page, httptest.NewRequest("GET", "/account", nil), &reqState{page: c})
	got := string(out)
	if !ok || strings.Count(got, "with an assistant") != 1 ||
		!strings.Contains(got, `<td>aaaaaaaa <span class="id-muted"`) || strings.Contains(got, `bbbbbbbb <span`) {
		t.Fatalf("%s", got)
	}
	// Other pages, and signed-out shoppers, are left alone.
	out, _ = b.decorateHTML(page, httptest.NewRequest("GET", "/", nil), &reqState{page: c})
	if strings.Contains(string(out), "with an assistant") {
		t.Error("labelled a page other than the account page")
	}
}
