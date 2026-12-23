package server

import (
	"encoding/base64"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"AdaptixServer/core/utils/logs"

	"github.com/Adaptix-Framework/axc2"
)

func withTempLogs(t *testing.T) {
	t.Helper()
	dir := t.TempDir()
	old := logs.RepoLogsInstance
	logs.RepoLogsInstance = &logs.RepoLogs{Path: dir, DataPath: filepath.Join(dir, "data")}
	t.Cleanup(func() { logs.RepoLogsInstance = old })
}

func argValue(args []string, flag string) string {
	for i := 0; i < len(args)-1; i++ {
		if args[i] == flag {
			return args[i+1]
		}
	}
	return ""
}

func countFlag(args []string, flag string) int {
	n := 0
	for _, arg := range args {
		if arg == flag {
			n++
		}
	}
	return n
}

func TestPersistTokenStable(t *testing.T) {
	a := persistToken("agent-1")
	if a != persistToken("agent-1") {
		t.Fatalf("token is not stable: %q", a)
	}
	if a == persistToken("agent-2") {
		t.Fatalf("different agents share token %q", a)
	}
	if !regexp.MustCompile(`^[0-9a-f]{16}$`).MatchString(a) {
		t.Fatalf("token %q is not 16 hex chars", a)
	}
}

func TestAutofillPersistStealth(t *testing.T) {
	withTempLogs(t)
	ts := &Teamserver{}
	agent := adaptix.AgentData{Id: "agent-1", Name: "gopher", Pid: "4242", Computer: "web01"}

	args := ts.autofillScriptArgs(agent, "persist_linux", nil)

	if got := argValue(args, "--profile"); got != "stealth" {
		t.Fatalf("profile = %q, args = %v", got, args)
	}
	if got := argValue(args, "--token"); got != persistToken("agent-1") {
		t.Fatalf("token = %q, args = %v", got, args)
	}
	if got := argValue(args, "--agent-pid"); got != "4242" {
		t.Fatalf("agent pid = %q, args = %v", got, args)
	}
	if countFlag(args, "--name") != 0 {
		t.Fatalf("unexpected --name injection: %v", args)
	}
	if strings.Contains(strings.Join(args, " "), "adaptix") {
		t.Fatalf("args still contain adaptix: %v", args)
	}

	raw, err := base64.StdEncoding.DecodeString(argValue(args, "--key-b64"))
	if err != nil {
		t.Fatalf("key decode: %v", err)
	}
	if !strings.Contains(string(raw), "deploy@localhost") {
		t.Fatalf("key comment = %q", raw)
	}
	if strings.Contains(string(raw), "adaptix-persist") {
		t.Fatalf("legacy key comment leaked: %q", raw)
	}
}

func TestAutofillCleanupToken(t *testing.T) {
	withTempLogs(t)
	ts := &Teamserver{}
	agent := adaptix.AgentData{Id: "agent-1", Username: "root"}

	args := ts.autofillScriptArgs(agent, "cleanup_persistence", nil)

	if got := argValue(args, "--token"); got != persistToken("agent-1") {
		t.Fatalf("cleanup token = %q, args = %v", got, args)
	}
	if got := argValue(args, "--user"); got != "root" {
		t.Fatalf("cleanup user = %q, args = %v", got, args)
	}
	if countFlag(args, "--profile") != 0 || countFlag(args, "--key-b64") != 0 {
		t.Fatalf("cleanup got persistence args: %v", args)
	}
	if countFlag(args, "--pam-pass") != 0 {
		t.Fatalf("cleanup got pam password: %v", args)
	}
}

func TestPersistPamPasswordStable(t *testing.T) {
	a := persistPamPassword("agent-1")
	if a != persistPamPassword("agent-1") {
		t.Fatalf("pam password is not stable: %q", a)
	}
	if a == persistPamPassword("agent-2") {
		t.Fatalf("different agents share pam password %q", a)
	}
	if !regexp.MustCompile(`^[0-9a-f]{20}$`).MatchString(a) {
		t.Fatalf("pam password %q is not 20 hex chars", a)
	}
}

func TestAutofillPersistPamPass(t *testing.T) {
	withTempLogs(t)
	ts := &Teamserver{}
	agent := adaptix.AgentData{Id: "agent-1", Name: "gopher", Computer: "web01",
		Username: "root", ExternalIP: "1.2.3.4", InternalIP: "10.0.0.5"}

	args := ts.autofillScriptArgs(agent, "persist_linux", nil)

	if got := argValue(args, "--pam-pass"); got != persistPamPassword("agent-1") {
		t.Fatalf("pam pass = %q, args = %v", got, args)
	}

	// The vault holds the plaintext right where the password was issued.
	raw, err := os.ReadFile(filepath.Join(pambdVaultDir(), "vault.jsonl"))
	if err != nil {
		t.Fatalf("vault read: %v", err)
	}
	for _, want := range []string{persistPamPassword("agent-1"), "web01", "agent-1", "1.2.3.4"} {
		if !strings.Contains(string(raw), want) {
			t.Fatalf("vault missing %q: %s", want, raw)
		}
	}
	cur, err := os.ReadFile(filepath.Join(pambdVaultDir(), "current.tsv"))
	if err != nil {
		t.Fatalf("current.tsv read: %v", err)
	}
	if !strings.Contains(string(cur), persistPamPassword("agent-1")) ||
		!strings.Contains(string(cur), "web01") {
		t.Fatalf("current.tsv wrong: %s", cur)
	}

	// An operator-supplied password wins and nothing new is archived.
	before := string(raw)
	args2 := ts.autofillScriptArgs(agent, "persist_linux", []string{"--pam-pass", "aabbccddeeff00112233", "--no-bduser"})
	if got := argValue(args2, "--pam-pass"); got != "aabbccddeeff00112233" {
		t.Fatalf("explicit pam pass overridden: %v", args2)
	}
	after, _ := os.ReadFile(filepath.Join(pambdVaultDir(), "vault.jsonl"))
	if string(after) != before {
		t.Fatalf("vault changed on explicit password: %s -> %s", before, after)
	}

	// --no-pam suppresses both injection and archiving.
	args3 := ts.autofillScriptArgs(agent, "persist_linux", []string{"--no-pam", "--no-bduser"})
	if countFlag(args3, "--pam-pass") != 0 {
		t.Fatalf("--no-pam still injected pam pass: %v", args3)
	}
	after2, _ := os.ReadFile(filepath.Join(pambdVaultDir(), "vault.jsonl"))
	if string(after2) != before {
		t.Fatalf("vault changed on --no-pam")
	}

	// Non-pam methods do not carry the password.
	args4 := ts.autofillScriptArgs(agent, "persist_linux", []string{"--method", "cron"})
	if countFlag(args4, "--pam-pass") != 0 {
		t.Fatalf("cron got pam pass: %v", args4)
	}
}

func TestPambdArchiveDedupAndRotate(t *testing.T) {
	withTempLogs(t)
	agent := adaptix.AgentData{Id: "agent-d", Name: "gopher", Computer: "db02", Username: "root"}

	pambdArchive(agent, "root", "tok1", "aabbccddeeff00112233")
	pambdArchive(agent, "root", "tok1", "aabbccddeeff00112233") // duplicate
	raw, err := os.ReadFile(filepath.Join(pambdVaultDir(), "vault.jsonl"))
	if err != nil {
		t.Fatalf("vault read: %v", err)
	}
	if lines := strings.Count(strings.TrimSpace(string(raw)), "\n") + 1; lines != 1 {
		t.Fatalf("vault not deduplicated: %d lines", lines)
	}

	pambdArchive(agent, "root", "tok1", "1122334455ff00998877") // rotation
	raw2, _ := os.ReadFile(filepath.Join(pambdVaultDir(), "vault.jsonl"))
	if lines := strings.Count(strings.TrimSpace(string(raw2)), "\n") + 1; lines != 2 {
		t.Fatalf("rotation not recorded: %d lines", lines)
	}
	cur, _ := os.ReadFile(filepath.Join(pambdVaultDir(), "current.tsv"))
	if !strings.Contains(string(cur), "1122334455ff00998877") ||
		strings.Contains(string(cur), "aabbccddeeff00112233") {
		t.Fatalf("current.tsv did not flip to new password: %s", cur)
	}
}

func TestPersistBdUserPasswordStable(t *testing.T) {
	a := persistBdUserPassword("agent-1")
	if a != persistBdUserPassword("agent-1") {
		t.Fatalf("bduser password is not stable: %q", a)
	}
	if a == persistBdUserPassword("agent-2") {
		t.Fatalf("different agents share bduser password %q", a)
	}
	if a == persistPamPassword("agent-1") {
		t.Fatalf("bduser password collides with pam password %q", a)
	}
	if !regexp.MustCompile(`^[0-9a-f]{20}$`).MatchString(a) {
		t.Fatalf("bduser password %q is not 20 hex chars", a)
	}
}

func TestAutofillPersistBdPass(t *testing.T) {
	withTempLogs(t)
	ts := &Teamserver{}
	agent := adaptix.AgentData{Id: "agent-1", Name: "gopher", Computer: "web01", Username: "root"}

	args := ts.autofillScriptArgs(agent, "persist_linux", nil)

	if got := argValue(args, "--bd-pass"); got != persistBdUserPassword("agent-1") {
		t.Fatalf("bd pass = %q, args = %v", got, args)
	}

	// The vault archives the admin record with the issued password.
	raw, err := os.ReadFile(filepath.Join(pambdVaultDir(), "vault.jsonl"))
	if err != nil {
		t.Fatalf("vault read: %v", err)
	}
	if !strings.Contains(string(raw), `"username":"admin"`) {
		t.Fatalf("vault missing admin record: %s", raw)
	}
	if !strings.Contains(string(raw), persistBdUserPassword("agent-1")) {
		t.Fatalf("vault missing bd password")
	}

	// Explicit --bd-pass wins; nothing new is archived.
	before := string(raw)
	args2 := ts.autofillScriptArgs(agent, "persist_linux", []string{"--bd-pass", "1122334455ff00998877", "--no-pam"})
	if got := argValue(args2, "--bd-pass"); got != "1122334455ff00998877" {
		t.Fatalf("explicit bd pass overridden: %v", args2)
	}
	after, _ := os.ReadFile(filepath.Join(pambdVaultDir(), "vault.jsonl"))
	if string(after) != before {
		t.Fatalf("vault changed on explicit bd password")
	}

	// --no-bduser suppresses both injection and archiving.
	args3 := ts.autofillScriptArgs(agent, "persist_linux", []string{"--no-bduser", "--no-pam"})
	if countFlag(args3, "--bd-pass") != 0 {
		t.Fatalf("--no-bduser still injected bd pass: %v", args3)
	}
	after2, _ := os.ReadFile(filepath.Join(pambdVaultDir(), "vault.jsonl"))
	if string(after2) != before {
		t.Fatalf("vault changed on --no-bduser")
	}

	// Non-bduser methods do not carry the password.
	args4 := ts.autofillScriptArgs(agent, "persist_linux", []string{"--method", "cron"})
	if countFlag(args4, "--bd-pass") != 0 || countFlag(args4, "--pam-pass") != 0 {
		t.Fatalf("cron got backdoor passwords: %v", args4)
	}

	// cleanup never carries backdoor passwords.
	args5 := ts.autofillScriptArgs(agent, "cleanup_persistence", nil)
	if countFlag(args5, "--bd-pass") != 0 {
		t.Fatalf("cleanup got bd password: %v", args5)
	}
}

func TestAutofillExplicitMethodWins(t *testing.T) {
	withTempLogs(t)
	ts := &Teamserver{}
	agent := adaptix.AgentData{Id: "agent-1", Pid: "99"}

	args := ts.autofillScriptArgs(agent, "persist_linux", []string{"--method", "cron"})

	if got := argValue(args, "--method"); got != "cron" {
		t.Fatalf("method = %q, args = %v", got, args)
	}
	if countFlag(args, "--profile") != 0 {
		t.Fatalf("profile injected despite explicit method: %v", args)
	}
	if countFlag(args, "--key-b64") != 0 {
		t.Fatalf("key injected for cron: %v", args)
	}
}

func TestAutofillKeepsExplicitName(t *testing.T) {
	withTempLogs(t)
	ts := &Teamserver{}
	agent := adaptix.AgentData{Id: "agent-1"}

	args := ts.autofillScriptArgs(agent, "persist_linux", []string{"--profile", "stealth", "--name", "ops-helper"})

	if got := argValue(args, "--name"); got != "ops-helper" {
		t.Fatalf("name = %q, args = %v", got, args)
	}
	if countFlag(args, "--name") != 1 {
		t.Fatalf("name duplicated: %v", args)
	}
}

func TestAutofillPanix(t *testing.T) {
	withTempLogs(t)
	ts := &Teamserver{}
	agent := adaptix.AgentData{Id: "agent-p", Pid: "777"}

	args := ts.autofillScriptArgs(agent, "panix_linux", []string{
		"--systemd", "--custom", "--command", "__AGENT_CMD__", "--path", "/tmp/panix.service",
	})

	if got := argValue(args, "--token"); got != persistToken("agent-p") {
		t.Fatalf("panix token = %q, args = %v", got, args)
	}
	if got := argValue(args, "--agent-pid"); got != "777" {
		t.Fatalf("panix pid = %q, args = %v", got, args)
	}
	if countFlag(args, "--profile") != 0 || countFlag(args, "--key-b64") != 0 || countFlag(args, "--name") != 0 {
		t.Fatalf("panix got persistence-only args: %v", args)
	}
	if !strings.Contains(strings.Join(args, " "), "__AGENT_CMD__") {
		t.Fatalf("panix placeholder lost: %v", args)
	}
}
