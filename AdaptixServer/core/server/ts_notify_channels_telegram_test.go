package server

import (
	"AdaptixServer/core/profile"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestNotifyChannelRegistryHasTelegram(t *testing.T) {
	ts, _ := newAutomationTestTeamserver(t, []profile.TsAutoExecRule{{ID: "rule-a"}})

	channel, exists := ts.NotifyChannel(NotifyChannelTelegram)
	if !exists {
		t.Fatal("telegram channel must be registered")
	}
	if channel.Name() == "" || channel.SecretLabel() == "" {
		t.Fatal("channel metadata must be populated")
	}
	if channel.Configured() {
		t.Fatal("telegram channel must start unconfigured")
	}
}

func TestTelegramChannelRequiresTokenAndChat(t *testing.T) {
	ts, _ := newAutomationTestTeamserver(t, []profile.TsAutoExecRule{{ID: "rule-a"}})

	if err := ts.TsAutomationChannelSet(NotifyChannelTelegram, "123456:tok", ""); err != nil {
		t.Fatalf("set channel: %v", err)
	}
	channel, _ := ts.NotifyChannel(NotifyChannelTelegram)
	if channel.Configured() {
		t.Fatal("channel needs both bot token and chat id")
	}
	if err := ts.TsAutomationChannelSet(NotifyChannelTelegram, "", "6924662987"); err != nil {
		t.Fatalf("set chat id: %v", err)
	}
	if !channel.Configured() {
		t.Fatal("channel must be configured once token and chat id are set")
	}
	if got := channel.Masked(); !strings.HasPrefix(got, "1234") || strings.Contains(got, "56:tok") {
		t.Fatalf("masked = %q", got)
	}
}

func TestSendTelegramPostsSendMessage(t *testing.T) {
	var gotPath string
	var got struct {
		ChatID string `json:"chat_id"`
		Text   string `json:"text"`
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.Path
		body, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(body, &got)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"ok":true,"result":{"message_id":1}}`))
	}))
	defer srv.Close()

	oldBase := telegramAPIBase
	telegramAPIBase = srv.URL
	t.Cleanup(func() { telegramAPIBase = oldBase })

	if err := sendTelegram("123456:tok", "-1001", "标题", "正文"); err != nil {
		t.Fatalf("sendTelegram: %v", err)
	}
	if gotPath != "/bot123456:tok/sendMessage" {
		t.Fatalf("path = %q", gotPath)
	}
	if got.ChatID != "-1001" {
		t.Fatalf("chat_id = %q", got.ChatID)
	}
	if !strings.Contains(got.Text, "标题") || !strings.Contains(got.Text, "正文") {
		t.Fatalf("text = %q", got.Text)
	}
}

func TestSendTelegramFailureIsError(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"ok":false,"description":"Bad Request: chat not found"}`))
	}))
	defer srv.Close()
	oldBase := telegramAPIBase
	telegramAPIBase = srv.URL
	t.Cleanup(func() { telegramAPIBase = oldBase })

	if err := sendTelegram("123456:tok", "1", "t", "b"); err == nil || !strings.Contains(err.Error(), "chat not found") {
		t.Fatalf("error = %v", err)
	}
}
