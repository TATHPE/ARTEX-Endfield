package server

import (
	"encoding/json"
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
