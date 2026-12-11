package telegram

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

const testToken = "123456:SECRET-token"

func TestSendRedactsToken(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte(`{"ok":true,"result":{"id":1,"is_bot":true,"username":"bot"}}`))
	}))

	bot, err := newBot(testToken, srv.URL+"/bot%s/%s")
	if err != nil {
		t.Fatal(err)
	}

	// Closed server makes the request fail with an error embedding the URL.
	srv.Close()

	err = bot.Send("hi", 1)
	if err == nil {
		t.Fatal("want error")
	}
	if strings.Contains(err.Error(), testToken) || !strings.Contains(err.Error(), "<token>") {
		t.Fatalf("token not redacted: %v", err)
	}
}

func TestNewBotRedactsToken(t *testing.T) {
	srv := httptest.NewServer(http.NotFoundHandler())
	endpoint := srv.URL + "/bot%s/%s"
	srv.Close()

	_, err := newBot(testToken, endpoint)
	if err == nil {
		t.Fatal("want error")
	}
	if strings.Contains(err.Error(), testToken) || !strings.Contains(err.Error(), "<token>") {
		t.Fatalf("token not redacted: %v", err)
	}
}
