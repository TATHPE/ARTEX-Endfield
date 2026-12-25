package server

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestSSServiceItemParsesFaviconMMH3(t *testing.T) {
	raw := json.RawMessage(`{"domain":"www.example.com","ip":"192.0.2.10","port":"443","service":"http","url":"https://www.example.com/","title":"T","status":200,"products":["nginx"],"faviconmmh3":"123456789","icon":""}`)
	var it ssServiceItem
	if err := json.Unmarshal(raw, &it); err != nil {
		t.Fatal(err)
	}
	if it.FaviconMMH3 != "123456789" {
		t.Fatalf("expected FaviconMMH3=123456789, got %q", it.FaviconMMH3)
	}
	if it.Status == nil || *it.Status != 200 {
		t.Fatalf("expected Status=200, got %v", it.Status)
	}
	if len(it.Products) != 1 || it.Products[0] != "nginx" {
		t.Fatalf("expected Products=[nginx], got %v", it.Products)
	}
}

func TestSSExtractPasswordOutput(t *testing.T) {
	cases := []struct {
		name string
		in   string
		want string
		ok   bool
	}{
		{"password with slash and newline", "4g>zb%tAb/nj5>Sq\n", "4g>zb%tAb/nj5>Sq", true},
		{"empty", "", "", false},
		{"shell error with spaces rejected", "Error: No such container: scope-sentry", "", false},
		{"too long rejected", strings.Repeat("a", 129), "", false},
	}
	for _, c := range cases {
		got, ok := ssExtractPasswordOutput(c.in)
		if ok != c.ok || (ok && got != c.want) {
			t.Errorf("%s: got (%q,%v) want (%q,%v)", c.name, got, ok, c.want, c.ok)
		}
	}
}
