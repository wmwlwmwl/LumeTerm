package sshmanager

import (
	"strings"
	"testing"
)

func buildSnapshotSample(sections [][2]string) string {
	var builder strings.Builder
	for _, section := range sections {
		builder.WriteString("\n" + gitSnapshotMarker + ":" + section[0] + "\n")
		builder.WriteString(section[1])
	}
	return builder.String()
}

func TestParseGitSnapshotOutput(t *testing.T) {
	output := buildSnapshotSample([][2]string{
		{"CHECK", "true\n\n" + gitSnapshotMarker + ":CHECK_EXIT:0\n"},
		{"STATUS", " M foo.txt\n?? bar baz.txt\n\n" + gitSnapshotMarker + ":STATUS_EXIT:0\n"},
		{"BRANCH", "feature\u00a0one\n\n" + gitSnapshotMarker + ":BRANCH_EXIT:0\n"},
		{"BRANCHES", "dev\nfeature\u00a0one\nmain\n\n" + gitSnapshotMarker + ":BRANCHES_EXIT:0\n"},
		{"REMOTE", "origin\n\n" + gitSnapshotMarker + ":REMOTE_EXIT:0\n"},
		{"UPSTREAM", "origin/main\n\n" + gitSnapshotMarker + ":UPSTREAM_EXIT:0\n"},
		{"HEAD", "abc123\n\n" + gitSnapshotMarker + ":HEAD_EXIT:0\n"},
		{"UPSTREAM_HEAD", "abc123\n\n" + gitSnapshotMarker + ":UPSTREAM_HEAD_EXIT:0\n"},
		{"CONFIG_LOCAL", gitSnapshotMarker + ":CONFIG_LOCAL_EXIT:1\n"},
		{"CONFIG_GLOBAL", "file:/home/u/.gitconfig\t/home/u/.gitmessage\n\n" + gitSnapshotMarker + ":CONFIG_GLOBAL_EXIT:0\n"},
		{"LOG", "abc\x1fabc\x1fAlice\x1f2026-01-01 10:00\x1fsubject\nM\tfoo.txt\n\n" + gitSnapshotMarker + ":LOG_EXIT:0\n"},
	})
	payload := parseGitSnapshotOutput(output, true)
	if payload["success"] != true {
		t.Fatalf("success = %v", payload["success"])
	}
	if payload["isRepository"] != true {
		t.Fatalf("isRepository = %v", payload["isRepository"])
	}
	if payload["status"] != " M foo.txt\n?? bar baz.txt" {
		t.Fatalf("status = %q", payload["status"])
	}
	if payload["statusFailed"] != false {
		t.Fatalf("statusFailed = %v", payload["statusFailed"])
	}
	if payload["branch"] != "feature\u00a0one" || payload["upstream"] != "origin/main" {
		t.Fatalf("branch/upstream = %v/%v", payload["branch"], payload["upstream"])
	}
	branches, ok := payload["branches"].([]string)
	if !ok || len(branches) != 3 || branches[0] != "dev" || branches[1] != "feature\u00a0one" || branches[2] != "main" {
		t.Fatalf("branches = %#v", payload["branches"])
	}
	if payload["configGlobal"] != "file:/home/u/.gitconfig\t/home/u/.gitmessage" {
		t.Fatalf("configGlobal = %q", payload["configGlobal"])
	}
	if payload["logsFailed"] != false {
		t.Fatalf("logsFailed = %v", payload["logsFailed"])
	}
	if !strings.Contains(snapshotText(payload["logs"]), "M\tfoo.txt") {
		t.Fatalf("logs = %q", payload["logs"])
	}
}

func TestParseGitSnapshotOutputNotRepository(t *testing.T) {
	output := buildSnapshotSample([][2]string{
		{"CHECK", "fatal: not a git repository (or any of the parent directories): .git\n\n" + gitSnapshotMarker + ":CHECK_EXIT:128\n"},
	})
	payload := parseGitSnapshotOutput(output, true)
	if payload["isRepository"] != false {
		t.Fatalf("isRepository = %v", payload["isRepository"])
	}
	if !strings.Contains(snapshotText(payload["checkOutput"]), "not a git repository") {
		t.Fatalf("checkOutput = %q", payload["checkOutput"])
	}
	if _, ok := payload["logs"]; !ok {
		t.Fatalf("logs key missing")
	}
}

func TestParseGitSnapshotOutputSkipsLogs(t *testing.T) {
	output := buildSnapshotSample([][2]string{
		{"CHECK", "true\n\n" + gitSnapshotMarker + ":CHECK_EXIT:0\n"},
		{"STATUS", gitSnapshotMarker + ":STATUS_EXIT:0\n"},
	})
	payload := parseGitSnapshotOutput(output, false)
	if _, ok := payload["logs"]; ok {
		t.Fatalf("logs should be omitted")
	}
	if _, ok := payload["logsFailed"]; ok {
		t.Fatalf("logsFailed should be omitted")
	}
}

func TestParseGitSnapshotEmptyRepository(t *testing.T) {
	output := buildSnapshotSample([][2]string{
		{"CHECK", "true\n\n" + gitSnapshotMarker + ":CHECK_EXIT:0\n"},
		{"STATUS", gitSnapshotMarker + ":STATUS_EXIT:0\n"},
		{"LOG", "fatal: your current branch 'main' does not have any commits yet\n\n" + gitSnapshotMarker + ":LOG_EXIT:128\n"},
	})
	payload := parseGitSnapshotOutput(output, true)
	if payload["logsFailed"] != false {
		t.Fatalf("logsFailed = %v", payload["logsFailed"])
	}
	if payload["logs"] != "" {
		t.Fatalf("logs = %q", payload["logs"])
	}
}

func TestBuildGitSnapshotCommand(t *testing.T) {
	command, err := buildGitSnapshotCommand("/srv/it's app", true)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !strings.Contains(command, gitSnapshotMarker+":LOG") {
		t.Fatalf("log section missing: %s", command)
	}
	if !strings.HasPrefix(command, "sh -c ") {
		t.Fatalf("command should run under sh: %s", command)
	}
	if !strings.Contains(command, "/srv/it") {
		t.Fatalf("repo path missing: %s", command)
	}
	if !strings.Contains(command, "commit.template") {
		t.Fatalf("commit template lookup missing: %s", command)
	}
	if !strings.Contains(command, gitSnapshotMarker+":BRANCHES") {
		t.Fatalf("branches section missing: %s", command)
	}
	if !strings.Contains(command, "for-each-ref") || !strings.Contains(command, "refs/heads/") {
		t.Fatalf("branches section should use for-each-ref: %s", command)
	}

	shortCommand, err := buildGitSnapshotCommand("/srv/app", false)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if strings.Contains(shortCommand, gitSnapshotMarker+":LOG") {
		t.Fatalf("log section should be omitted: %s", shortCommand)
	}

	if _, err := buildGitSnapshotCommand("relative/path", true); err == nil {
		t.Fatalf("relative repo path should fail")
	}
}

func TestNormalizeGitArgumentsRemoteCommands(t *testing.T) {
	for _, name := range []string{"fetch", "pull"} {
		args, err := normalizeGitArguments([]string{name})
		if err != nil {
			t.Fatalf("normalizeGitArguments(%q) unexpected error: %v", name, err)
		}
		if len(args) != 1 || args[0] != name {
			t.Fatalf("normalizeGitArguments(%q) = %#v", name, args)
		}
	}
	if _, err := normalizeGitArguments([]string{"clone"}); err == nil {
		t.Fatalf("clone should be rejected")
	}
}

func snapshotText(value interface{}) string {
	text, _ := value.(string)
	return text
}
