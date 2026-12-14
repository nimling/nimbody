package test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/labstack/echo/v5"
	"github.com/nimling/nimbody/v2/cli"
	"github.com/nimling/nimbody/v2/mcp"
	"github.com/nimling/nimbody/v2/respond"
	"github.com/spf13/cobra"
	"github.com/stretchr/testify/assert"
)

func cliTree() *cobra.Command {
	root := &cobra.Command{Use: "demo"}
	article := &cobra.Command{Use: "article", Short: "Articles"}
	run := func(cmd *cobra.Command, args []string) error { return nil }
	get := &cobra.Command{Use: "get [id]", Short: "Read articles", Example: "demo article get 42", RunE: run}
	get.Flags().Bool("json", false, "print json")
	create := &cobra.Command{Use: "create", Short: "Add an article", RunE: run}
	remove := &cobra.Command{Use: "delete <id>", Short: "Remove an article", RunE: run}
	hidden := &cobra.Command{Use: "secret", Short: "Kept from tools", RunE: run, Annotations: map[string]string{cli.AnnotationMCP: cli.AccessNone}}
	article.AddCommand(get, create, remove, hidden)
	login := &cobra.Command{Use: "login", Short: "Sign in", RunE: run}
	root.AddCommand(article, login, cli.SkillCommand("demo", "---\nname: demo\n---\n"))
	return root
}

func TestCLIToolsAnnotateEveryCommandAndSkipTooling(t *testing.T) {
	tools := cli.Tools(cliTree(), "/bin/demo")
	byName := map[string]mcp.Tool{}
	for _, tool := range tools {
		byName[tool.Name] = tool
	}
	assert.Len(t, byName, 3, "get, create and delete, without login, skill or the opted out command")
	assert.Equal(t, true, byName["article_get"].Annotations["readOnlyHint"])
	assert.Contains(t, byName["article_get"].Description, "example: demo article get 42")
	assert.NotContains(t, byName["article_get"].Description, "confirm with the user")
	assert.Equal(t, false, byName["article_create"].Annotations["readOnlyHint"])
	assert.Contains(t, byName["article_create"].Description, "confirm with the user")
	assert.Equal(t, true, byName["article_delete"].Annotations["destructiveHint"])
}

func TestCLIAccessAnnotationOverridesTheVerb(t *testing.T) {
	cmd := &cobra.Command{Use: "get", Annotations: map[string]string{cli.AnnotationMCP: mcp.AccessWrite}}
	assert.Equal(t, mcp.AccessWrite, cli.Access(cmd))
	assert.Equal(t, mcp.AccessRead, cli.Access(&cobra.Command{Use: "list"}))
	assert.Equal(t, mcp.AccessDestructive, cli.Access(&cobra.Command{Use: "revoke"}))
}

func TestCLIExecuteMapsUnknownCommandToTwoWithAHint(t *testing.T) {
	root := cliTree()
	var stderr bytes.Buffer
	root.SetErr(&stderr)
	root.SetOut(&bytes.Buffer{})
	root.SetArgs([]string{"no-such"})
	assert.Equal(t, cli.ExitRejected, cli.Execute(root))
	assert.Contains(t, stderr.String(), "unknown command")
	assert.Contains(t, stderr.String(), "Run 'demo --help' for usage.")
}

func TestCLIExitCodes(t *testing.T) {
	assert.Equal(t, cli.ExitOK, cli.ExitCode(nil))
	assert.Equal(t, cli.ExitFailure, cli.ExitCode(errors.New("boom")))
	assert.Equal(t, cli.ExitRejected, cli.ExitCode(cli.Rejected("bad", "")))
	assert.Equal(t, cli.ExitRefused, cli.ExitCode(cli.Refused("no", "")))
	assert.Equal(t, cli.ExitUnauthenticated, cli.ExitCode(cli.Unauthenticated("who", "run demo login")))
	assert.Equal(t, cli.ExitInterrupted, cli.ExitCode(context.Canceled))
	assert.Equal(t, cli.ExitRejected, cli.ExitCode(errors.New(`unknown flag: --nope`)))

	var stderr bytes.Buffer
	cli.Report(&stderr, "demo", cli.Unauthenticated("not signed in", "Run 'demo login'."))
	assert.Equal(t, "demo: not signed in\nRun 'demo login'.\n", stderr.String())
}

func TestCLISkillGetWritesToStdout(t *testing.T) {
	root := cliTree()
	var stdout, stderr bytes.Buffer
	root.SetOut(&stdout)
	root.SetErr(&stderr)
	root.SetArgs([]string{"skill", "get"})
	assert.NoError(t, root.Execute())
	assert.Contains(t, stdout.String(), "name: demo")
	assert.Empty(t, stderr.String())
}

func TestCLIPrintFormats(t *testing.T) {
	rows := []byte(`[{"id":"a1","title":"Orion","weight":0},{"id":"b2","title":"Ny nettside","weight":1}]`)

	var plain bytes.Buffer
	assert.NoError(t, cli.Print(&plain, rows, cli.FormatPlain))
	assert.Equal(t, "id\ttitle\tweight\na1\tOrion\t0\nb2\tNy nettside\t1\n", plain.String())

	var table bytes.Buffer
	assert.NoError(t, cli.Print(&table, rows, cli.FormatTable))
	assert.Contains(t, table.String(), "ID  TITLE        WEIGHT")
	assert.Contains(t, table.String(), "2 rows")
	assert.NotContains(t, table.String(), "\x1b[", "a buffer is no terminal, so no colour")

	var asJSON bytes.Buffer
	assert.NoError(t, cli.Print(&asJSON, rows, cli.FormatJSON))
	assert.True(t, strings.HasPrefix(asJSON.String(), "[\n  {"))

	assert.Equal(t, cli.FormatJSON, cli.FormatFor(&bytes.Buffer{}, false), "a pipe gets json so scripts, jq and mcp read every field")
	assert.Equal(t, cli.FormatJSON, cli.FormatFor(&bytes.Buffer{}, true))
}

func TestCLIColourObeysNoColor(t *testing.T) {
	t.Setenv("CLICOLOR_FORCE", "1")
	assert.True(t, cli.Colour(&bytes.Buffer{}))
	t.Setenv("NO_COLOR", "1")
	assert.False(t, cli.Colour(&bytes.Buffer{}))
}

func TestMCPAnnotateMarksWritesForConfirmation(t *testing.T) {
	read := mcp.Annotate(mcp.Tool{Description: "read"}, mcp.AccessRead)
	assert.Equal(t, "read", read.Description)
	assert.Equal(t, true, read.Annotations["readOnlyHint"])
	destructive := mcp.Annotate(mcp.Tool{Description: "drop"}, mcp.AccessDestructive)
	assert.Equal(t, true, destructive.Annotations["destructiveHint"])
	assert.Contains(t, destructive.Description, "confirm with the user")
}

func demoPlugin() cli.Plugin {
	return cli.Plugin{Name: "demo", Owner: "nimling", Description: "Demo", Skill: "---\nname: demo\n---\n", Version: func() string { return "v1.2.3" }}
}

func TestCLIPluginWritesManifestMarketplaceAndSkill(t *testing.T) {
	dir := t.TempDir()
	version, err := demoPlugin().Write(dir, "/bin/demo")
	assert.NoError(t, err)
	assert.True(t, strings.HasPrefix(version, "v1.2.3-"), "the version is the cli version plus a content hash")

	manifest, err := os.ReadFile(filepath.Join(dir, ".claude-plugin", "plugin.json"))
	assert.NoError(t, err)
	assert.Contains(t, string(manifest), `"command": "/bin/demo"`)
	assert.Contains(t, string(manifest), `"mcp"`)
	skill, err := os.ReadFile(filepath.Join(dir, "skills", "demo", "SKILL.md"))
	assert.NoError(t, err)
	assert.Contains(t, string(skill), "name: demo")

	other := demoPlugin()
	other.Skill += "changed\n"
	changed, _ := other.Write(t.TempDir(), "/bin/demo")
	assert.NotEqual(t, version, changed, "a changed skill changes the version, so status sees drift")
}

func TestCLIPluginDesktopKeepsEveryOtherEntry(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("APPDATA", home)
	path, err := cli.DesktopConfigPath()
	assert.NoError(t, err)
	assert.NoError(t, os.MkdirAll(filepath.Dir(path), 0o755))
	assert.NoError(t, os.WriteFile(path, []byte(`{"theme":"dark","mcpServers":{"other":{"command":"other"}}}`), 0o644))

	_, err = demoPlugin().InstallDesktop()
	assert.NoError(t, err)
	body, _ := os.ReadFile(path)
	assert.Contains(t, string(body), `"theme": "dark"`)
	assert.Contains(t, string(body), `"other"`)
	assert.Contains(t, string(body), `"demo"`)
}

func TestCLIPluginStatusReportsMissing(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	want, have, err := demoPlugin().Drift()
	assert.NoError(t, err)
	assert.NotEmpty(t, want)
	assert.Empty(t, have)
}

func TestCLIToolsKeepARunnableCommandThatHasChildren(t *testing.T) {
	root := &cobra.Command{Use: "demo"}
	run := func(cmd *cobra.Command, args []string) error { return nil }
	look := &cobra.Command{Use: "look", Short: "Look at the page", RunE: run}
	look.AddCommand(&cobra.Command{Use: "marks", Short: "Look with marks", RunE: run})
	root.AddCommand(look)
	names := []string{}
	for _, tool := range cli.Tools(root, "/bin/demo") {
		names = append(names, tool.Name)
	}
	assert.ElementsMatch(t, []string{"look", "look_marks"}, names)
}

func skillTree() fstest.MapFS {
	return fstest.MapFS{
		"demo/SKILL.md":               {Data: []byte("---\nname: demo\n---\n")},
		"demo/references/commands.md": {Data: []byte("# commands\n")},
		"demo-pr/SKILL.md":            {Data: []byte("---\nname: demo-pr\n---\n")},
	}
}

func TestCLISkillTreeGetsAnyFileAndInstallsEverySkill(t *testing.T) {
	for args, want := range map[string]string{"": "name: demo\n", "references/commands.md": "# commands", "demo-pr/SKILL.md": "name: demo-pr"} {
		root := &cobra.Command{Use: "demo"}
		root.AddCommand(cli.SkillTreeCommand("demo", skillTree()))
		var stdout bytes.Buffer
		root.SetOut(&stdout)
		root.SetErr(&bytes.Buffer{})
		root.SetArgs(append([]string{"skill", "get"}, strings.Fields(args)...))
		assert.NoError(t, root.Execute(), args)
		assert.Contains(t, stdout.String(), want, args)
	}

	t.Setenv("HOME", t.TempDir())
	written, err := cli.InstallSkillTree(skillTree(), false)
	assert.NoError(t, err)
	assert.Len(t, written, 2)
	home, _ := os.UserHomeDir()
	_, err = os.Stat(filepath.Join(home, ".claude", "skills", "demo", "references", "commands.md"))
	assert.NoError(t, err)
}

func TestCLISkillTreeInstallHoldsExactlyTheTree(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	skills := filepath.Join(home, ".claude", "skills")
	assert.NoError(t, os.MkdirAll(filepath.Join(skills, "other"), 0o755))
	assert.NoError(t, os.WriteFile(filepath.Join(skills, "other", "SKILL.md"), []byte("other"), 0o644))
	assert.NoError(t, os.MkdirAll(filepath.Join(skills, "demo", "references"), 0o755))
	assert.NoError(t, os.WriteFile(filepath.Join(skills, "demo", "references", "old.md"), []byte("old"), 0o644))
	assert.NoError(t, os.Symlink(filepath.Join(skills, "other", "SKILL.md"), filepath.Join(skills, "demo", "linked.md")))

	tree := skillTree()
	delete(tree, "demo/references/commands.md")
	_, err := cli.InstallSkillTree(tree, false)
	assert.NoError(t, err)

	_, err = os.Stat(filepath.Join(skills, "demo", "SKILL.md"))
	assert.NoError(t, err)
	_, err = os.Stat(filepath.Join(skills, "demo", "references"))
	assert.True(t, os.IsNotExist(err), "a file the tree does not hold goes, and its emptied folder with it")
	_, err = os.Lstat(filepath.Join(skills, "demo", "linked.md"))
	assert.NoError(t, err, "a symlink is never removed")
	_, err = os.Stat(filepath.Join(skills, "other", "SKILL.md"))
	assert.NoError(t, err, "another skill in ~/.claude/skills stays")
}

func TestCLIPluginTreeVersionMovesWithAnySkill(t *testing.T) {
	plugin := demoPlugin()
	plugin.Tree = skillTree()
	dir := t.TempDir()
	first, err := plugin.Write(dir, "/bin/demo")
	assert.NoError(t, err)
	_, err = os.Stat(filepath.Join(dir, "skills", "demo-pr", "SKILL.md"))
	assert.NoError(t, err)

	changed := skillTree()
	changed["demo-pr/SKILL.md"] = &fstest.MapFile{Data: []byte("---\nname: demo-pr\n---\nmore\n")}
	plugin.Tree = changed
	second, _ := plugin.Write(t.TempDir(), "/bin/demo")
	assert.NotEqual(t, first, second)
}

func TestCLIPluginSkillsHoldExactlyTheTree(t *testing.T) {
	plugin := demoPlugin()
	plugin.Tree = skillTree()
	dir := t.TempDir()
	_, err := plugin.Write(dir, "/bin/demo")
	assert.NoError(t, err)

	smaller := skillTree()
	delete(smaller, "demo/references/commands.md")
	delete(smaller, "demo-pr/SKILL.md")
	plugin.Tree = smaller
	_, err = plugin.Write(dir, "/bin/demo")
	assert.NoError(t, err)

	_, err = os.Stat(filepath.Join(dir, "skills", "demo", "SKILL.md"))
	assert.NoError(t, err)
	_, err = os.Stat(filepath.Join(dir, "skills", "demo", "references"))
	assert.True(t, os.IsNotExist(err), "a reference the tree dropped goes, and its emptied folder with it")
	_, err = os.Stat(filepath.Join(dir, "skills", "demo-pr"))
	assert.True(t, os.IsNotExist(err), "a skill the tree dropped goes from the plugin's own folder")
}

func TestCLIPluginHostSkillsKeepEveryOtherSkill(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	skills := filepath.Join(home, ".agents", "skills")
	assert.NoError(t, os.MkdirAll(filepath.Join(skills, "other"), 0o755))
	assert.NoError(t, os.WriteFile(filepath.Join(skills, "other", "SKILL.md"), []byte("other"), 0o644))
	assert.NoError(t, os.MkdirAll(filepath.Join(skills, "demo"), 0o755))
	assert.NoError(t, os.WriteFile(filepath.Join(skills, "demo", "old.md"), []byte("old"), 0o644))

	plugin := demoPlugin()
	plugin.Tree = skillTree()
	plugin.Hosts = []cli.Host{cli.Codex}
	root := &cobra.Command{Use: "demo"}
	root.AddCommand(cli.PluginCommand(plugin))
	root.SetOut(&bytes.Buffer{})
	root.SetErr(&bytes.Buffer{})
	root.SetArgs([]string{"plugin", "install", "--codex"})
	assert.NoError(t, root.Execute())

	_, err := os.Stat(filepath.Join(skills, "other", "SKILL.md"))
	assert.NoError(t, err, "a skill of another tool in a shared folder stays")
	_, err = os.Stat(filepath.Join(skills, "demo", "old.md"))
	assert.True(t, os.IsNotExist(err), "a file the tree does not hold goes from the tree's own skill")
	_, err = os.Stat(filepath.Join(skills, "demo", "references", "commands.md"))
	assert.NoError(t, err)
}

func fakeClaude(t *testing.T, installs string) (string, string) {
	bin := t.TempDir()
	log := filepath.Join(t.TempDir(), "claude.log")
	list := filepath.Join(t.TempDir(), "list.json")
	assert.NoError(t, os.WriteFile(list, []byte(installs), 0o644))
	script := "#!/bin/sh\necho \"$(pwd -P) $*\" >> \"" + log + "\"\ncase \"$*\" in\n\"plugin list --json\") cat \"" + list + "\" ;;\n\"plugin marketplace list --json\") echo '[]' ;;\nesac\n"
	assert.NoError(t, os.WriteFile(filepath.Join(bin, "claude"), []byte(script), 0o755))
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	return log, list
}

func TestCLIPluginInstallUpdatesEveryClaudeScope(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	project, _ := filepath.EvalSymlinks(t.TempDir())
	gone := filepath.Join(t.TempDir(), "gone")
	log, _ := fakeClaude(t, `[
		{"id":"demo@demo","version":"v1.0.0-old","scope":"user"},
		{"id":"demo@demo","version":"v1.0.0-old","scope":"local","projectPath":"`+project+`"},
		{"id":"demo@demo","version":"v1.0.0-old","scope":"local","projectPath":"`+gone+`"},
		{"id":"other@other","version":"v9","scope":"local","projectPath":"`+project+`"}
	]`)
	root := &cobra.Command{Use: "demo"}
	root.AddCommand(cli.PluginCommand(demoPlugin()))
	var stderr bytes.Buffer
	root.SetOut(&bytes.Buffer{})
	root.SetErr(&stderr)
	root.SetArgs([]string{"plugin", "install"})
	assert.NoError(t, root.Execute())

	calls, _ := os.ReadFile(log)
	assert.Contains(t, string(calls), " plugin update demo@demo --scope user\n", "the user scope is updated in place")
	assert.Contains(t, string(calls), project+" plugin update demo@demo --scope local\n", "a local install is updated from its own project folder")
	assert.NotContains(t, string(calls), gone, "a project folder that is gone is skipped")
	assert.NotContains(t, string(calls), "other@other")
	assert.Contains(t, stderr.String(), "skipped the local scope of "+gone+", the folder is gone")
}

func TestCLIPluginStatusRefusesAClaudeScopeBehind(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	executable, err := cli.Executable()
	assert.NoError(t, err)
	want := demoPlugin().Manifest(executable).Version
	project := t.TempDir()
	_, list := fakeClaude(t, `[
		{"id":"demo@demo","version":"`+want+`","scope":"user"},
		{"id":"demo@demo","version":"v1.0.0-old","scope":"local","projectPath":"`+project+`"}
	]`)
	status := func() (string, error) {
		root := &cobra.Command{Use: "demo"}
		root.AddCommand(cli.PluginCommand(demoPlugin()))
		var stdout bytes.Buffer
		root.SetOut(&stdout)
		root.SetErr(&bytes.Buffer{})
		root.SetArgs([]string{"plugin", "status"})
		err := root.Execute()
		return stdout.String(), err
	}

	out, err := status()
	assert.Equal(t, cli.ExitRefused, cli.ExitCode(err))
	assert.Contains(t, err.Error(), "the local scope of "+project+" at v1.0.0-old")
	assert.Contains(t, out, "installed "+want+" for claude in the user scope\n")
	assert.Contains(t, out, "installed v1.0.0-old for claude in the local scope of "+project+"\n")

	assert.NoError(t, os.WriteFile(list, []byte(`[{"id":"demo@demo","version":"`+want+`","scope":"user"},{"id":"demo@demo","version":"`+want+`","scope":"local","projectPath":"`+project+`"}]`), 0o644))
	_, err = status()
	assert.NoError(t, err)

	assert.NoError(t, os.WriteFile(list, []byte(`[]`), 0o644))
	_, err = status()
	assert.Equal(t, cli.ExitRefused, cli.ExitCode(err), "installed in no scope is refused")
}

func TestCLIToolsDropArgsFromACommandThatTakesNone(t *testing.T) {
	root := &cobra.Command{Use: "demo"}
	run := func(cmd *cobra.Command, args []string) error { return nil }
	root.AddCommand(
		&cobra.Command{Use: "status", RunE: run, Args: cobra.NoArgs},
		&cobra.Command{Use: "open", RunE: run, Args: cobra.ExactArgs(2)},
		&cobra.Command{Use: "pick", RunE: run, Args: cobra.MatchAll(cobra.ExactArgs(1), cobra.OnlyValidArgs), ValidArgs: []string{"one\tthe first"}},
		&cobra.Command{Use: "get <id>", RunE: run, Args: cobra.NoArgs},
		&cobra.Command{Use: "free", RunE: run},
	)
	byName := map[string]map[string]any{}
	for _, tool := range cli.Tools(root, "/bin/demo") {
		byName[tool.Name] = tool.InputSchema["properties"].(map[string]any)
	}
	assert.NotContains(t, byName["status"], "args")
	assert.Contains(t, byName["status"], "flags")
	for _, name := range []string{"open", "pick", "get", "free"} {
		assert.Contains(t, byName[name], "args", name)
	}
}

func TestCLIFormatIsJSONWhenAnMCPToolRunsTheCli(t *testing.T) {
	t.Setenv("NIMBODY_MCP", "1")
	assert.Equal(t, cli.FormatJSON, cli.FormatFor(&bytes.Buffer{}, false), "a tool result keeps every field, nested ones included")
}

func TestCLIToolsTakeThePageACommandNames(t *testing.T) {
	root := &cobra.Command{Use: "demo"}
	run := func(cmd *cobra.Command, args []string) error { return nil }
	root.AddCommand(
		&cobra.Command{Use: "open", Short: "Open a view", RunE: run, Annotations: map[string]string{cli.AnnotationMCP: mcp.AccessRead, cli.AnnotationMCPPage: "open"}},
		&cobra.Command{Use: "get", Short: "Read a view", RunE: run},
	)
	byName := map[string]mcp.Tool{}
	for _, tool := range cli.Tools(root, "/bin/demo") {
		byName[tool.Name] = tool
	}
	assert.Equal(t, "open", byName["open"].Page)
	assert.Equal(t, "", byName["get"].Page)
}

func TestCLIToolsTakeTheImageKeyACommandNames(t *testing.T) {
	root := &cobra.Command{Use: "demo"}
	run := func(cmd *cobra.Command, args []string) error { return nil }
	root.AddCommand(
		&cobra.Command{Use: "shot", Short: "A screenshot", RunE: run, Annotations: map[string]string{cli.AnnotationMCP: mcp.AccessRead, cli.AnnotationMCPImage: "path"}},
		&cobra.Command{Use: "get", Short: "Read a view", RunE: run},
	)
	byName := map[string]mcp.Tool{}
	for _, tool := range cli.Tools(root, "/bin/demo") {
		byName[tool.Name] = tool
	}
	assert.Equal(t, "path", byName["shot"].Image)
	assert.Equal(t, "", byName["get"].Image)
}

type toolArticle struct {
	ID    string `json:"id"`
	Title string `json:"title"`
}

func typedTree() *cobra.Command {
	settings := &cli.Settings{Name: "demo", Prefix: "DEMO_", Keys: []cli.Setting{{Key: "client_secret", Env: "DEMO_CLIENT_SECRET", Flag: "client-secret", Secret: true}}}
	root := &cobra.Command{Use: "demo", Short: "Operate the demo api"}
	settings.Flags(root)
	root.PersistentFlags().String("client-secret", "", "the client secret")
	run := func(cmd *cobra.Command, args []string) error { return nil }
	article := &cobra.Command{Use: "article", Short: "Articles"}
	get := cli.PutOutput[[]toolArticle](&cobra.Command{Use: "get <id> [more...]", Short: "Read articles", RunE: run})
	get.Flags().Int("limit", 0, "rows per page")
	get.Flags().StringSlice("tag", nil, "tags to match")
	get.Flags().Bool("draft", false, "drafts only")
	get.Flags().String("owner", "", "owner to match")
	_ = get.MarkFlagRequired("owner")
	article.AddCommand(get)
	root.AddCommand(article)
	return root
}

func TestCLIToolsLegacyInputIsTheDefaultAndSkipsSecrets(t *testing.T) {
	tools := cli.Tools(typedTree(), "/bin/demo")
	schema := tools[0].InputSchema["properties"].(map[string]any)
	assert.Contains(t, schema, "args")
	flags := schema["flags"].(map[string]any)["properties"].(map[string]any)
	assert.Contains(t, flags, "limit")
	assert.NotContains(t, flags, "client-secret", "a secret setting is never a tool argument")
	assert.NotNil(t, tools[0].OutputSchema)
}

func TestCLIToolsTypedInputPerFlagAndPositional(t *testing.T) {
	root := typedTree()
	root.Annotations[cli.AnnotationMCPInput] = cli.InputTyped
	tool := cli.Tools(root, "/bin/demo")[0]
	properties := tool.InputSchema["properties"].(map[string]any)
	assert.NotContains(t, properties, "args")
	assert.NotContains(t, properties, "flags")
	assert.NotContains(t, properties, "client-secret")
	assert.Equal(t, "string", properties["article_id"].(map[string]any)["type"], "an id positional is named for what it holds")
	assert.Equal(t, "array", properties["more"].(map[string]any)["type"])
	assert.Equal(t, "integer", properties["limit"].(map[string]any)["type"])
	assert.Equal(t, "boolean", properties["draft"].(map[string]any)["type"])
	assert.Equal(t, map[string]any{"type": "string"}, properties["tag"].(map[string]any)["items"])
	assert.Equal(t, []string{"article_id", "owner"}, tool.InputSchema["required"])
	assert.Equal(t, false, tool.InputSchema["additionalProperties"])
	data := tool.OutputSchema["properties"].(map[string]any)["data"].(map[string]any)
	assert.Equal(t, []any{"array", "null"}, data["type"])
}

func TestCLIToolsTypedRunMapsBackToArgv(t *testing.T) {
	root := typedTree()
	root.Annotations[cli.AnnotationMCPInput] = cli.InputTyped
	tool := cli.Tools(root, "/bin/echo")[0]
	text, failed := tool.Run(context.Background(), []byte(`{"article_id":"-42","more":["a","b"],"limit":5,"draft":true,"tag":["x","y"]}`), nil)
	assert.False(t, failed)
	assert.Equal(t, "article get --draft=true --limit=5 --tag=x --tag=y -- -42 a b\n", text)
	text, failed = tool.Run(context.Background(), []byte(`{"args":["7"],"flags":{"limit":2}}`), nil)
	assert.False(t, failed, "a host holding the old tool list still calls with args and flags")
	assert.Equal(t, "article get --limit=2 7\n", text)
	text, failed = tool.Run(context.Background(), []byte(`{"client-secret":"x"}`), nil)
	assert.True(t, failed)
	assert.Equal(t, "article get takes no input client-secret", text)
}

func TestCLIServeSendsInstructionsAndStructuredContent(t *testing.T) {
	root := typedTree()
	assert.Contains(t, cli.GetInstructions(root, "demo"), "The demo tools: Operate the demo api.")
	root.Annotations[cli.AnnotationMCPInstructions] = "Use demo for articles."
	assert.Equal(t, "Use demo for articles.", cli.GetInstructions(root, "demo"))

	answer := func(text string) func(context.Context, json.RawMessage, func(respond.Step)) (string, bool) {
		return func(context.Context, json.RawMessage, func(respond.Step)) (string, bool) { return text, false }
	}
	schema := map[string]any{"type": "object"}
	server := &mcp.Server{Name: "demo", Version: "v1", Instructions: "Use demo for articles.", Tools: []mcp.Tool{
		{Name: "article_get", OutputSchema: schema, Run: answer("[{\"id\":\"a\"}]\n1 of 3 rows\n")},
		{Name: "article_plain", Run: answer(`[{"id":"a"}]`)},
	}}
	replies := mcpSession(t, server,
		`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{}}`,
		`{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"article_get","arguments":{}}}`,
		`{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"article_get","arguments":{"jq":".[0]"}}}`,
		`{"jsonrpc":"2.0","id":4,"method":"tools/call","params":{"name":"article_plain","arguments":{}}}`,
	)
	byID := map[float64]map[string]any{}
	for _, reply := range replies {
		byID[reply["id"].(float64)] = reply["result"].(map[string]any)
	}
	assert.Equal(t, "Use demo for articles.", byID[1]["instructions"])
	assert.Equal(t, map[string]any{"data": []any{map[string]any{"id": "a"}}}, byID[2]["structuredContent"])
	assert.Nil(t, byID[3]["structuredContent"], "a shaped result no longer matches the output schema")
	assert.Nil(t, byID[4]["structuredContent"], "no declared output, no structured content")
}

func TestCLIToolsDestructiveNeedsUserInteraction(t *testing.T) {
	byName := map[string]mcp.Tool{}
	for _, tool := range cli.Tools(cliTree(), "/bin/demo") {
		byName[tool.Name] = tool
	}
	assert.Equal(t, true, byName["article_delete"].Meta[mcp.MetaUserInteraction])
	assert.Nil(t, byName["article_get"].Meta[mcp.MetaUserInteraction])

	server := &mcp.Server{Name: "demo", Version: "v1", Tools: []mcp.Tool{byName["article_delete"]}}
	replies := mcpSession(t, server, `{"jsonrpc":"2.0","id":1,"method":"tools/list"}`)
	listed := replies[0]["result"].(map[string]any)["tools"].([]any)[0].(map[string]any)["_meta"].(map[string]any)
	assert.Equal(t, true, listed[mcp.MetaUserInteraction])
	assert.Equal(t, "ui://demo/run", listed["ui"].(map[string]any)["resourceUri"])
}

func TestCLIOperationExampleReachesCommandAndTool(t *testing.T) {
	operation := mcp.Define(mcp.Spec{Name: "article_get", Description: "Read one article", Method: "GET", Path: "/articles/:article_id", Access: mcp.AccessRead, Example: "demo article get 42"},
		func(ctx *echo.Context, in struct {
			ArticleID string `param:"article_id" json:"article_id"`
		}) (toolArticle, error) {
			return toolArticle{}, nil
		})
	assert.Equal(t, "demo article get 42", cli.OperationCommand(operation, nil).Example)
	assert.Contains(t, operation.Tool().Description, "example: demo article get 42")
	assert.LessOrEqual(t, len([]rune(mcp.Describe(strings.Repeat("x", 5000), ""))), mcp.DescriptionLimit)
}

type sent struct {
	method, path, contentType string
	query                     url.Values
	body                      []byte
}

func recordSend(into *sent) cli.Send {
	return func(cmd *cobra.Command, method, path string, query url.Values, contentType string, body []byte) ([]byte, error) {
		*into = sent{method: method, path: path, query: query, contentType: contentType, body: body}
		return []byte(`{"data":{"id":"1"},"request_id":"r"}`), nil
	}
}

func TestCLIBodyFlagsNestDecodeAndRefuseBoth(t *testing.T) {
	body := cli.Body{Data: `{"title":"Orion"}`, Sets: []string{"owner.email=a@x.no", "tags=[\"news\"]", "count=3"}}
	payload, contentType, err := body.Get(nil)
	assert.NoError(t, err)
	assert.Equal(t, cli.ContentTypeJSON, contentType)
	assert.JSONEq(t, `{"title":"Orion","owner":{"email":"a@x.no"},"tags":["news"],"count":3}`, string(payload))

	payload, _, err = (&cli.Body{File: "-"}).Get(strings.NewReader(`{"a":1}`))
	assert.NoError(t, err)
	assert.JSONEq(t, `{"a":1}`, string(payload))

	_, _, err = (&cli.Body{Data: "{}", File: "x.json"}).Get(nil)
	assert.Equal(t, cli.ExitRejected, cli.ExitCode(err))
	_, _, err = (&cli.Body{Sets: []string{"nokey"}}).Get(nil)
	assert.Equal(t, cli.ExitRejected, cli.ExitCode(err))

	file := filepath.Join(t.TempDir(), "logo.png")
	assert.NoError(t, os.WriteFile(file, []byte("png"), 0o600))
	payload, contentType, err = (&cli.Body{Upload: file, Sets: []string{"name=logo"}}).Get(nil)
	assert.NoError(t, err)
	assert.True(t, strings.HasPrefix(contentType, "multipart/form-data; boundary="))
	assert.Contains(t, string(payload), `name="name"`)
	assert.Contains(t, string(payload), `filename="logo.png"`)

	template := filepath.Join(t.TempDir(), "login.html")
	assert.NoError(t, os.WriteFile(template, []byte("<p>{{.App.Name}}</p>"), 0o600))
	settings := filepath.Join(t.TempDir(), "settings.json")
	assert.NoError(t, os.WriteFile(settings, []byte(`{"a":1}`), 0o600))
	payload, _, err = (&cli.Body{Sets: []string{"template=@" + template, "settings=@" + settings}}).Get(nil)
	assert.NoError(t, err)
	assert.JSONEq(t, `{"template":"<p>{{.App.Name}}</p>","settings":{"a":1}}`, string(payload))
	_, _, err = (&cli.Body{Sets: []string{"template=@" + filepath.Join(t.TempDir(), "missing.html")}}).Get(nil)
	assert.Equal(t, cli.ExitRejected, cli.ExitCode(err))
	payload, _, err = (&cli.Body{Upload: file, Sets: []string{"name=@" + template}}).Get(nil)
	assert.NoError(t, err)
	assert.Contains(t, string(payload), "<p>{{.App.Name}}</p>")
}

func TestCLIAPICommandReachesAnyPath(t *testing.T) {
	var got sent
	root := &cobra.Command{Use: "demo", SilenceErrors: true, SilenceUsage: true}
	root.AddCommand(cli.APICommand(recordSend(&got), &cli.Output{}))
	root.SetOut(&bytes.Buffer{})
	root.SetArgs([]string{"api", "post", "/api/articles", "--set", "title=Orion"})
	assert.NoError(t, root.Execute())
	assert.Equal(t, sent{method: "POST", path: "/api/articles", contentType: cli.ContentTypeJSON, query: url.Values{}, body: []byte(`{"title":"Orion"}`)}, got)

	api, _, _ := root.Find([]string{"api"})
	root.SetArgs([]string{"api", "GET", "/api/articles"})
	assert.NoError(t, root.Execute())
	assert.Equal(t, mcp.AccessRead, cli.Access(api), "a GET through api is a read, so a protected config does not ask")

	root.SetArgs([]string{"api", "FETCH", "/x"})
	assert.Equal(t, cli.ExitRejected, cli.ExitCode(root.Execute()))
	root.SetArgs([]string{"api", "GET", "x"})
	assert.Equal(t, cli.ExitRejected, cli.ExitCode(root.Execute()))
}

func TestCLIResourceTableBuildsVerbsExamplesAndShortcuts(t *testing.T) {
	var got sent
	table := cli.Table{Name: "demo", Send: recordSend(&got), Output: &cli.Output{}, Fill: map[string]func() (string, error){"app": func() (string, error) { return "my-app", nil }}, Resources: []cli.Resource{{
		Name: "app", Short: "Apps",
		Verbs: []cli.Verb{
			{Name: "get", Short: "Read apps", Method: http.MethodGet, Paths: []string{"/api/app", "/api/app/{id}"}},
			{Name: "delete", Short: "Remove an app", Method: http.MethodDelete, Paths: []string{"", "/api/app/{id}"}},
		},
		Children: []cli.Resource{{Name: "client", Short: "Clients of the app", Verbs: []cli.Verb{
			{Name: "create", Short: "Add a client", Method: http.MethodPost, Paths: []string{"/api/app/{app}/client"}, Body: true},
			{Name: "rotate", Short: "Rotate a secret", Method: http.MethodPost, Paths: []string{"", "/api/app/{app}/client/{id}/rotate"}, Example: "demo app client rotate 7"},
		}}},
	}}}
	root := &cobra.Command{Use: "demo"}
	table.Mount(root)
	root.SetOut(&bytes.Buffer{})
	root.SetErr(&bytes.Buffer{})

	get, _, _ := root.Find([]string{"app", "get"})
	assert.Equal(t, "get [id]", get.Use)
	assert.Equal(t, "demo app get\ndemo app get <id>", get.Example)
	remove, _, _ := root.Find([]string{"app", "delete"})
	assert.Equal(t, "delete <id>", remove.Use)
	assert.Equal(t, mcp.AccessDestructive, cli.Access(remove))
	create, _, _ := root.Find([]string{"app", "client", "create"})
	assert.Equal(t, "create", create.Use, "a filled placeholder is no positional")
	assert.Contains(t, create.Example, "demo app client create --set name=Orion")
	rotate, _, _ := root.Find([]string{"app", "client", "rotate"})
	assert.Equal(t, "demo app client rotate 7", rotate.Example)

	root.SetArgs([]string{"app", "client", "create", "--set", "name=ci"})
	assert.NoError(t, root.Execute())
	assert.Equal(t, "/api/app/my-app/client", got.path)
	assert.JSONEq(t, `{"name":"ci"}`, string(got.body))

	root.SetArgs([]string{"client", "rotate", "a b"})
	assert.NoError(t, root.Execute(), "a child name used once is a hidden top level shortcut")
	assert.Equal(t, "/api/app/my-app/client/a%20b/rotate", got.path)

	root.SetArgs([]string{"app", "delete"})
	assert.Equal(t, cli.ExitRejected, cli.ExitCode(root.Execute()))

	for _, tool := range cli.Tools(root, "/bin/demo") {
		assert.Contains(t, tool.Description, "example: demo ", tool.Name)
	}
}

func TestCLICompletionAutoInstallsUnderTheDataDir(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_DATA_HOME", filepath.Join(home, "data"))
	t.Setenv("SHELL", "/bin/zsh")
	root := &cobra.Command{Use: "demo", SilenceErrors: true, SilenceUsage: true}
	root.AddCommand(cli.CompletionCommand(root, "---\nname: demo\n---\n"))
	var stdout, stderr bytes.Buffer
	root.SetOut(&stdout)
	root.SetErr(&stderr)
	for range 2 {
		root.SetArgs([]string{"completion", "--auto", "--skill"})
		assert.NoError(t, root.Execute())
	}
	_, err := os.Stat(filepath.Join(home, "data", "demo", "completions", "_demo"))
	assert.NoError(t, err)
	rc, _ := os.ReadFile(filepath.Join(home, ".zshrc"))
	assert.Equal(t, 1, strings.Count(string(rc), "# >>> demo completion >>>"), "a second run keeps one managed block")
	_, err = os.Stat(filepath.Join(home, ".claude", "skills", "demo", "SKILL.md"))
	assert.NoError(t, err)
	assert.Empty(t, stdout.String())

	root = &cobra.Command{Use: "demo", SilenceErrors: true, SilenceUsage: true}
	root.AddCommand(cli.CompletionCommand(root, ""))
	root.SetOut(&stdout)
	root.SetArgs([]string{"completion", "bash"})
	assert.NoError(t, root.Execute())
	assert.Contains(t, stdout.String(), "bash completion")
	root.SetArgs([]string{"completion"})
	assert.Equal(t, cli.ExitRejected, cli.ExitCode(root.Execute()))
}

func TestCLIVersionPrintsTheBuildAndTheServer(t *testing.T) {
	previous := cli.Version
	t.Cleanup(func() { cli.Version = previous })
	cli.Version = "v1.2.3"
	root := &cobra.Command{Use: "demo"}
	root.AddCommand(cli.VersionCommand(func(context.Context) (string, error) { return "v1.3.0", nil }))
	var out bytes.Buffer
	root.SetOut(&out)
	root.SetArgs([]string{"version"})
	assert.NoError(t, root.Execute())
	assert.JSONEq(t, `{"version":"v1.2.3","server":"v1.3.0"}`, out.String())

	newAuthService(t, false)
	settings := credentialSettings(t, nil)
	server, err := (&cli.Client{LoginPath: "/api/auth/login", TokenPath: "/api/auth/cli/token", RevokePath: "/api/auth/cli/revoke", IdentityPath: "/api/me", AppHeader: "X-App-Slug", Settings: settings}).GetServerVersion(context.Background())
	assert.NoError(t, err)
	assert.Equal(t, "v9.9.9", server)
}

func TestCLINotifierChecksOncePerDayAndCanBeTurnedOff(t *testing.T) {
	previous := cli.Version
	t.Cleanup(func() { cli.Version = previous })
	cli.Version = "v1.2.3"
	t.Setenv("HOME", t.TempDir())
	t.Setenv("NIMBODY_MCP", "")
	asked := 0
	notifier := &cli.Notifier{Settings: &cli.Settings{Name: "demo", Prefix: "DEMO_"}, Hint: "Run 'go install example.test/demo@latest'.", Latest: func(context.Context) (string, error) {
		asked++
		return "v1.4.0", nil
	}}
	note, err := notifier.Check(context.Background())
	assert.NoError(t, err)
	assert.Contains(t, note, "a newer demo is out, v1.4.0, this is v1.2.3. Run 'go install example.test/demo@latest'.")
	assert.Contains(t, note, "DEMO_NO_UPDATE_NOTIFIER=1")
	_, _ = notifier.Check(context.Background())
	assert.Equal(t, 1, asked, "the answer is cached for a day")

	t.Setenv("DEMO_NO_UPDATE_NOTIFIER", "1")
	note, _ = notifier.Check(context.Background())
	assert.Empty(t, note)

	assert.True(t, cli.Newer("v1.10.0", "v1.9.9"))
	assert.True(t, cli.Newer("v1.2.3", "v1.2.3-tst"))
	assert.False(t, cli.Newer("v1.2.3-tst", "v1.2.3"))
	assert.False(t, cli.Newer("dev", "v1.0.0"))
}

var cliHosts = []cli.Host{cli.Claude, cli.Codex, cli.Gemini, cli.OpenCode}

func hostPlugin(t *testing.T, hosts []cli.Host, found ...string) (*cobra.Command, string, *bytes.Buffer) {
	home := t.TempDir()
	bin := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("PATH", bin)
	for _, name := range found {
		script := "#!/bin/sh\necho \"" + name + " $*\" >> \"" + filepath.Join(home, "ran") + "\"\n"
		assert.NoError(t, os.WriteFile(filepath.Join(bin, name), []byte(script), 0o755))
	}
	plugin := demoPlugin()
	plugin.Hosts = hosts
	root := &cobra.Command{Use: "demo", SilenceUsage: true, SilenceErrors: true}
	root.AddCommand(cli.PluginCommand(plugin))
	var stdout bytes.Buffer
	root.SetOut(&stdout)
	root.SetErr(&bytes.Buffer{})
	root.SetIn(&bytes.Buffer{})
	return root, home, &stdout
}

func TestCLIPluginInstallsForEveryPickedHost(t *testing.T) {
	root, home, stdout := hostPlugin(t, cliHosts, "codex", "gemini")
	config := filepath.Join(home, ".config", "opencode", "opencode.json")
	assert.NoError(t, os.MkdirAll(filepath.Dir(config), 0o755))
	assert.NoError(t, os.WriteFile(config, []byte(`{"theme":"dark","mcp":{"servers":{"other":{"type":"local","command":["other"]}}}}`), 0o644))

	root.SetArgs([]string{"plugin", "install", "--codex", "--gemini", "--opencode"})
	assert.NoError(t, root.Execute())

	ran, _ := os.ReadFile(filepath.Join(home, "ran"))
	table, _ := os.ReadFile(filepath.Join(home, ".codex", "config.toml"))
	assert.Contains(t, string(table), "[mcp_servers.demo]\ncommand = ")
	assert.Contains(t, string(table), `args = ["mcp"]`)
	assert.Contains(t, string(ran), "gemini extensions install "+filepath.Join(home, ".demo", "gemini")+" --consent")
	for _, dir := range []string{".agents", filepath.Join(".demo", "gemini"), filepath.Join(".config", "opencode")} {
		skill, err := os.ReadFile(filepath.Join(home, dir, "skills", "demo", "SKILL.md"))
		assert.NoError(t, err, dir)
		assert.Contains(t, string(skill), "name: demo", dir)
	}
	extension, _ := os.ReadFile(filepath.Join(home, ".demo", "gemini", "gemini-extension.json"))
	assert.Contains(t, string(extension), `"version": "1.2.3-`)
	assert.Contains(t, string(extension), `"mcpServers"`)
	var written struct {
		Theme string `json:"theme"`
		MCP   struct {
			Servers map[string]struct {
				Type    string   `json:"type"`
				Command []string `json:"command"`
			} `json:"servers"`
		} `json:"mcp"`
	}
	body, _ := os.ReadFile(config)
	assert.NoError(t, json.Unmarshal(body, &written))
	assert.Equal(t, "dark", written.Theme)
	assert.Contains(t, written.MCP.Servers, "other")
	assert.Equal(t, "local", written.MCP.Servers["demo"].Type)
	assert.Equal(t, "mcp", written.MCP.Servers["demo"].Command[1])

	root.SetArgs([]string{"plugin", "status"})
	assert.NoError(t, root.Execute())
	for _, host := range []string{"codex", "gemini", "opencode"} {
		assert.Contains(t, stdout.String(), " for "+host)
	}
	assert.NotContains(t, stdout.String(), " for claude")
}

func TestCLIPluginInstallsForTheOneHostFoundAndAsksAmongSeveral(t *testing.T) {
	root, home, _ := hostPlugin(t, cliHosts, "codex")
	root.SetArgs([]string{"plugin", "install"})
	assert.NoError(t, root.Execute())
	table, _ := os.ReadFile(filepath.Join(home, ".codex", "config.toml"))
	assert.Contains(t, string(table), "[mcp_servers.demo]")

	root, home, _ = hostPlugin(t, cliHosts, "codex", "gemini")
	root.SetArgs([]string{"plugin", "install"})
	err := root.Execute()
	assert.Equal(t, cli.ExitRejected, cli.ExitCode(err))
	assert.Contains(t, err.Error(), "codex, gemini")
	_, missing := os.Stat(filepath.Join(home, "ran"))
	assert.True(t, os.IsNotExist(missing), "nothing is installed until a host is picked")

	root, _, _ = hostPlugin(t, cliHosts)
	root.SetArgs([]string{"plugin", "install"})
	assert.Equal(t, cli.ExitRefused, cli.ExitCode(root.Execute()))

	root, _, _ = hostPlugin(t, cliHosts)
	root.SetArgs([]string{"plugin", "install", "--codex", "--project"})
	assert.Equal(t, cli.ExitRejected, cli.ExitCode(root.Execute()))
}

func TestCLIPluginWithoutHostsTakesNoHostFlag(t *testing.T) {
	root := &cobra.Command{Use: "demo", SilenceUsage: true, SilenceErrors: true}
	root.AddCommand(cli.PluginCommand(demoPlugin()))
	root.SetErr(&bytes.Buffer{})
	root.SetArgs([]string{"plugin", "install", "--codex"})
	assert.ErrorContains(t, root.Execute(), "unknown flag")
}

func TestCLIPluginInstallsForTheDesktopHosts(t *testing.T) {
	root, home, stdout := hostPlugin(t, []cli.Host{cli.Desktop, cli.ChatGPT, cli.Antigravity})
	t.Setenv("APPDATA", home)
	table := filepath.Join(home, ".codex", "config.toml")
	assert.NoError(t, os.MkdirAll(filepath.Dir(table), 0o755))
	assert.NoError(t, os.WriteFile(table, []byte("model = \"o3\"\n\n[mcp_servers.demo]\ncommand = \"/old/demo\"\n\n[mcp_servers.demo.env]\nA = \"b\"\n\n[mcp_servers.other]\ncommand = \"other\"\n"), 0o644))
	servers := filepath.Join(home, ".gemini", "config", "mcp_config.json")
	assert.NoError(t, os.MkdirAll(filepath.Dir(servers), 0o755))
	assert.NoError(t, os.WriteFile(servers, []byte(`{"mcpServers":{"other":{"command":"other"}}}`), 0o644))

	root.SetArgs([]string{"plugin", "install", "--desktop", "--chatgpt", "--antigravity"})
	assert.NoError(t, root.Execute())

	body, _ := os.ReadFile(table)
	assert.Contains(t, string(body), "model = \"o3\"")
	assert.Contains(t, string(body), "[mcp_servers.other]\ncommand = \"other\"")
	assert.NotContains(t, string(body), "/old/demo")
	assert.NotContains(t, string(body), "[mcp_servers.demo.env]")
	assert.Equal(t, 1, strings.Count(string(body), "[mcp_servers.demo]"))
	body, _ = os.ReadFile(servers)
	assert.Contains(t, string(body), `"other"`)
	assert.Contains(t, string(body), `"demo"`)
	desktop, err := cli.DesktopConfigPath()
	assert.NoError(t, err)
	body, _ = os.ReadFile(desktop)
	assert.Contains(t, string(body), `"demo"`)
	for _, dir := range []string{".agents", filepath.Join(".gemini", "config")} {
		_, err := os.Stat(filepath.Join(home, dir, "skills", "demo", "SKILL.md"))
		assert.NoError(t, err, dir)
	}

	root.SetArgs([]string{"plugin", "status"})
	assert.NoError(t, root.Execute())
	for _, host := range []string{"desktop", "chatgpt", "antigravity"} {
		assert.Contains(t, stdout.String(), " for "+host)
	}
}
