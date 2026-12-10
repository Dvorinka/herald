package provider

import (
	"strings"
	"testing"

	"github.com/Dvorinka/herald/internal/store"
)

func TestListUnsubscribeHeadersPassThrough(t *testing.T) {
	text := "hello"
	raw, err := BuildMIME(store.Email{
		ID:      "em_test",
		Sender:  "sender@example.com",
		Subject: "Product update",
		Text:    &text,
		Headers: map[string]string{
			"List-Unsubscribe":      "<https://example.com/unsubscribe>, <mailto:unsubscribe@example.com>",
			"List-Unsubscribe-Post": "List-Unsubscribe=One-Click",
		},
	}, []string{"recipient@example.com"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	message := string(raw)
	for _, want := range []string{
		"List-Unsubscribe: <https://example.com/unsubscribe>, <mailto:unsubscribe@example.com>\r\n",
		"List-Unsubscribe-Post: List-Unsubscribe=One-Click\r\n",
	} {
		if !strings.Contains(message, want) {
			t.Fatalf("raw message missing %q:\n%s", want, message)
		}
	}
}
