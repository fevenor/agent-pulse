package adapters

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"agent-pulse/internal/config"
)

func hookTestJSON(t *testing.T, value any) []byte {
	t.Helper()
	raw, err := json.MarshalIndent(value, "", "    ")
	if err != nil {
		t.Fatal(err)
	}
	return append(raw, '\n')
}

// 插件可后于 AgentPulse 安装，也可与它共用一组；重复同步不能移动任何既有位置。
func TestHookSyncPreservesExistingPositions(t *testing.T) {
	for _, tc := range []struct {
		name, style string
		direct      bool
		mixed       bool
		noMatcher   bool
	}{
		{name: "独立分组", style: "hooks"},
		{name: "混合处理器", style: "hooks", mixed: true},
		{name: "省略空匹配条件", style: "hooks", mixed: true, noMatcher: true},
		{name: "命名分组", style: "named-hooks", mixed: true},
		{name: "直接处理器", style: "named-hooks", direct: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			exe := filepath.Join(root, "bridge")
			cfg := filepath.Join(root, "bridge.yaml")
			p := Package{Manifest: Manifest{ID: "sample", ConfigStyle: tc.style, Hooks: map[string]string{"SessionStart": "", "UserPromptSubmit": "", "Stop": ""}}}
			key := "hooks"
			if tc.style == "named-hooks" {
				key = "agent-pulse-sample"
			}
			events := map[string]any{}
			for event := range p.Hooks {
				owned := map[string]any{"type": "command", "command": hookCommand(hookCommandPrefix(exe, cfg, p.ID), event), "timeout": 5}
				foreign := map[string]any{"type": "command", "command": "echo other-plugin " + event, "timeout": 60}
				group := map[string]any{"matcher": "", "hooks": []any{owned}}
				if tc.mixed {
					group["hooks"] = []any{foreign, owned, foreign}
					group["description"] = "保留用户分组设置"
				}
				if tc.noMatcher {
					delete(group, "matcher")
				}
				var entry any = group
				if tc.direct {
					entry = owned
					p.DirectHooks = append(p.DirectHooks, event)
				}
				events[event] = []any{entry, map[string]any{"matcher": "", "hooks": []any{foreign}}, map[string]any{"matcher": "unused", "hooks": []any{}}}
			}
			raw := hookTestJSON(t, map[string]any{key: events, "user_setting": "保留中文"})
			request := ControlRequest{Operation: "configure", Package: p, BridgeExecutable: exe, BridgeConfig: cfg, Current: raw, Enable: true}
			for i := 0; i < 2; i++ {
				reply, err := ExecuteControl(request)
				if err != nil {
					t.Fatal(err)
				}
				if !bytes.Equal(reply.Content, raw) {
					t.Fatalf("第%d次同步改变了已有钩子位置、内容或文件格式\n%s", i+1, reply.Content)
				}
				request.Current = reply.Content
			}
		})
	}
}

func TestHookUpdateKeepsForeignHooksAndReplacesOwnedInPlace(t *testing.T) {
	root := t.TempDir()
	exe, cfg := filepath.Join(root, "bridge"), filepath.Join(root, "bridge.yaml")
	prefix := hookCommandPrefix(exe, cfg, "codex")
	old := map[string]any{"type": "command", "command": hookCommand(prefix, "Stop"), "timeout": 20}
	want := map[string]any{"type": "command", "command": hookCommand(prefix, "Stop"), "timeout": 5}
	foreign := map[string]any{"type": "command", "command": "echo other-plugin", "timeout": 60}
	otherBridge := map[string]any{"type": "command", "command": hookCommand(hookCommandPrefix(exe, cfg+".other", "codex"), "Stop"), "timeout": 60}
	group := func(matcher string, hooks ...any) any {
		if hooks == nil {
			hooks = []any{}
		}
		return map[string]any{"matcher": matcher, "hooks": hooks}
	}
	for _, tc := range []struct {
		name, matcher string
		direct        bool
		disable       bool
		retired       bool
		before, after []any
	}{
		{name: "独立组原位更新", before: []any{group("", old), group("", foreign)}, after: []any{group("", want), group("", foreign)}},
		{name: "混合组原位更新", before: []any{group("", foreign, old, otherBridge), group("", foreign)}, after: []any{group("", foreign, want, otherBridge), group("", foreign)}},
		{name: "仅在缺失时追加", before: []any{group("", foreign)}, after: []any{group("", foreign), group("", want)}},
		{name: "清理重复自有项", before: []any{group("", foreign, old, otherBridge, old), group("", old), group("", foreign)}, after: []any{group("", foreign, want, otherBridge), group("", foreign)}},
		{name: "单独分组更新匹配条件", matcher: "new", before: []any{group("old", old), group("old", foreign)}, after: []any{group("new", want), group("old", foreign)}},
		{name: "混合分组保留外来匹配条件", matcher: "new", before: []any{group("old", foreign, old), group("", otherBridge)}, after: []any{group("old", foreign), group("", otherBridge), group("new", want)}},
		{name: "直接处理器原位更新", direct: true, before: []any{old, foreign}, after: []any{want, foreign}},
		{name: "直接改为分组", before: []any{old, foreign}, after: []any{group("", want), foreign}},
		{name: "独立分组改为直接", direct: true, before: []any{group("", old), foreign}, after: []any{want, foreign}},
		{name: "混合分组改为直接", direct: true, before: []any{group("", old, foreign), otherBridge}, after: []any{group("", foreign), otherBridge, want}},
		{name: "禁用只移除自有项", disable: true, before: []any{group("", foreign, old, otherBridge), old, group("", old), group("empty")}, after: []any{group("", foreign, otherBridge), group("empty")}},
		{name: "移除不再声明的事件", retired: true, before: []any{group("", old, otherBridge), group("", foreign)}, after: []any{group("", otherBridge), group("", foreign)}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := Package{Manifest: Manifest{ID: "codex", ConfigStyle: "hooks", Hooks: map[string]string{"Stop": tc.matcher}}}
			if tc.direct {
				p.DirectHooks = []string{"Stop"}
			}
			if tc.retired {
				p.Hooks = nil
			}
			makeDocument := func(entries []any) []byte {
				return hookTestJSON(t, map[string]any{"hooks": map[string]any{"enabled": false, "Stop": entries}, "user_setting": "keep"})
			}
			raw := makeDocument(tc.before)
			reply, err := ExecuteControl(ControlRequest{Operation: "configure", Package: p, BridgeExecutable: exe, BridgeConfig: cfg, Current: raw, Enable: !tc.disable})
			if err != nil {
				t.Fatal(err)
			}
			var actual any
			if err = json.Unmarshal(reply.Content, &actual); err != nil {
				t.Fatal(err)
			}
			if !bytes.Equal(hookTestJSON(t, actual), makeDocument(tc.after)) {
				t.Fatalf("钩子更新改变了外来配置或没有原位更新\n实际：%s\n期望：%s", reply.Content, makeDocument(tc.after))
			}
			again, err := ExecuteControl(ControlRequest{Operation: "verify", Package: p, BridgeExecutable: exe, BridgeConfig: cfg, Current: reply.Content, Enable: !tc.disable})
			if err != nil || !bytes.Equal(again.Content, reply.Content) {
				t.Fatal("再次核对配置不幂等", err)
			}
		})
	}
}

// 经过随包控制进程的后台同步，无变化时也不能重写用户文件或安装快照。
func TestEnsureInstalledHooksDoesNotRewriteUnchangedConfig(t *testing.T) {
	for _, external := range []bool{false, true} {
		name := "内置生成器"
		if external {
			name = "随包控制入口"
		}
		t.Run(name, func(t *testing.T) {
			root := t.TempDir()
			exe, err := os.Executable()
			if err != nil {
				t.Fatal(err)
			}
			cfg, path := filepath.Join(root, "bridge.yaml"), filepath.Join(root, "hooks.json")
			c := config.Bridge{Adapters: config.AdapterUpdates{Directory: filepath.Join(root, "adapters"), Managed: map[string]string{"codex": path}}}
			p := Package{Manifest: Manifest{ID: "codex", Version: "1.0.0", ConfigStyle: "hooks", Hooks: map[string]string{"Stop": ""}}, SHA256: strings.Repeat("a", 64)}
			if external {
				t.Setenv("AGENT_PULSE_BUILTIN_CONTROL_FIXTURE", "1")
				p.Control = "adapter"
				if runtime.GOOS == "windows" {
					p.Control += ".exe"
				}
				program, err := os.ReadFile(exe)
				if err != nil {
					t.Fatal(err)
				}
				if err := AtomicFile(filepath.Join(packageDir(c.Adapters.Directory, p), p.Control), program, 0700); err != nil {
					t.Fatal(err)
				}
			}
			owned := map[string]any{"type": "command", "command": hookCommand(hookCommandPrefix(exe, cfg, "codex"), "Stop"), "timeout": 5}
			raw := hookTestJSON(t, map[string]any{"hooks": map[string]any{"Stop": []any{
				map[string]any{"matcher": "", "hooks": []any{owned}},
				map[string]any{"matcher": "", "hooks": []any{map[string]any{"type": "command", "command": "echo other-plugin", "timeout": 60}}},
			}}})
			if err = os.WriteFile(path, raw, 0600); err != nil {
				t.Fatal(err)
			}
			stamp := time.Unix(1600000000, 0)
			if err = os.Chtimes(path, stamp, stamp); err != nil {
				t.Fatal(err)
			}
			before, err := os.Stat(path)
			if err != nil {
				t.Fatal(err)
			}
			state := State{Installed: map[string]Installed{"codex": {Package: p, ConfigBefore: []byte("original-before"), ConfigAfter: []byte("original-after")}}, Rejected: map[string]string{}}
			statePath := filepath.Join(c.Adapters.Directory, "state.json")
			if err = AtomicJSON(statePath, state); err != nil {
				t.Fatal(err)
			}
			stateBefore, err := os.ReadFile(statePath)
			if err != nil {
				t.Fatal(err)
			}
			if err = ensureInstalledConfig(c, cfg, p, &state); err != nil {
				t.Fatal(err)
			}
			after, err := os.Stat(path)
			if err != nil {
				t.Fatal(err)
			}
			current, err := os.ReadFile(path)
			if err != nil || !bytes.Equal(current, raw) || !after.ModTime().Equal(before.ModTime()) {
				t.Fatal("无变化同步仍重写了宿主配置", err)
			}
			stateAfter, err := os.ReadFile(statePath)
			if err != nil || !bytes.Equal(stateBefore, stateAfter) {
				t.Fatal("无变化同步仍改写了安装快照", err)
			}
			if err = verifySetupHooks(c, cfg, "codex"); err != nil {
				t.Fatal("现有钩子的安装核验失败", err)
			}
		})
	}
}
