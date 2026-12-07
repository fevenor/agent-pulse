package adapters

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"

	"agent-pulse/internal/config"
)

// 只修改明确归本安装器所有的命令。未能解析用户配置时拒绝写入。
func hookConfig(c config.Bridge, configPath string, p Package, raw []byte) ([]byte, error) {
	return updateHookConfig(c, configPath, p, raw, true)
}

// 禁用与安装共用所有权匹配，只移除本 Bridge 配置所属的钩子。
func updateHookConfig(c config.Bridge, configPath string, p Package, raw []byte, enable bool) ([]byte, error) {
	if p.Control != "" {
		reply, err := control(context.Background(), c, configPath, p, "configure", raw, enable)
		return reply.Content, err
	}
	exe, err := os.Executable()
	if err != nil {
		return nil, err
	}
	return updateHookConfigWithExecutable(c, configPath, p, raw, enable, exe)
}

func updateHookConfigWithExecutable(c config.Bridge, configPath string, p Package, raw []byte, enable bool, exe string) ([]byte, error) {
	if p.Kind == "opencode-plugin" {
		return updateOpenCodeJSONC(c, p, raw, enable)
	}
	root := map[string]any{}
	if len(raw) > 0 {
		if json.Unmarshal(raw, &root) != nil || root == nil {
			return nil, errors.New("宿主配置必须为 JSON 对象；不覆盖无效配置")
		}
	}
	cfg, err := filepath.Abs(configPath)
	if err != nil {
		return nil, err
	}
	if p.ConfigStyle != "process-hooks" {
		if err := validateHookPaths(exe, cfg); err != nil {
			return nil, err
		}
	}
	prefix := hookCommandPrefix(exe, cfg, p.ID)
	if p.ConfigStyle == "process-hooks" {
		return updateProcessHookConfig(root, exe, cfg, p, enable)
	}
	{
		key := "hooks"
		if p.ConfigStyle == "named-hooks" {
			key = "agent-pulse-" + p.ID
		}
		events := map[string]any{}
		if value, exists := root[key]; exists {
			var ok bool
			events, ok = value.(map[string]any)
			if !ok {
				return nil, errors.New("hooks 配置必须为对象")
			}
		}
		windowsCommands := codexSharedWindowsCommands(c.Adapters.Managed[p.ID], events, prefix)
		// systemd不一定继承WSL_DISTRO_NAME；已安装的平台分支仍须保留，不能被后台同步抹掉。
		sharedCodex := p.ID == "codex" && runtime.GOOS == "linux" && strings.HasPrefix(filepath.ToSlash(c.Adapters.Managed[p.ID]), "/mnt/") && (os.Getenv("WSL_DISTRO_NAME") != "" || len(windowsCommands) > 0)
		direct := map[string]bool{}
		for _, event := range p.DirectHooks {
			direct[event] = true
		}
		if enable {
			for event := range p.Hooks {
				if _, exists := events[event]; !exists {
					events[event] = []any{}
				}
			}
		}
		for event, value := range events {
			entries, ok := value.([]any)
			if !ok {
				if event == "enabled" {
					continue
				}
				return nil, errors.New("hook 事件配置必须为数组")
			}
			matcher, wanted := p.Hooks[event]
			var handler map[string]any
			var replacement any
			if enable && wanted {
				// Codex的结束和中断事件上限为三秒；其他事件保留冷启动余量。
				timeout := 5
				if p.ID == "codex" && (event == "SessionEnd" || event == "Interrupt") {
					timeout = 3
				}
				handler = map[string]any{"type": "command", "command": hookCommand(prefix, event), "timeout": timeout}
				if sharedCodex {
					windows := windowsCommands[event]
					if windows == "" {
						windows, err = codexWSLCommand(exe, cfg, event)
						if err != nil {
							return nil, err
						}
					}
					handler["command_windows"] = windows
				}
				replacement = map[string]any{"matcher": matcher, "hooks": []any{handler}}
				if direct[event] {
					replacement = handler
				}
			}
			placed := false
			kept := []any{}
			for _, entry := range entries {
				group, ok := entry.(map[string]any)
				if !ok {
					return nil, errors.New("hook 条目必须为对象")
				}
				if command, ok := group["command"].(string); ok && ownsHookCommand(command, prefix) {
					if replacement != nil && !placed {
						kept = append(kept, replacement)
						placed = true
					}
					continue
				}
				if list, ok := group["hooks"].([]any); ok {
					rest := []any{}
					firstOwned := -1
					for _, item := range list {
						h, ok := item.(map[string]any)
						if !ok {
							return nil, errors.New("hook 命令条目无效")
						}
						command, _ := h["command"].(string)
						if ownsHookCommand(command, prefix) || sharedCodex && ownedWindowsCodex(command, event) {
							if firstOwned < 0 {
								firstOwned = len(rest)
							}
						} else {
							rest = append(rest, item)
						}
					}
					if firstOwned >= 0 {
						// Codex信任绑定组和处理器位置；已有自有项优先原位替换。
						if replacement != nil && !placed {
							sameMatcher := group["matcher"] == matcher || group["matcher"] == nil && matcher == ""
							if direct[event] && len(rest) == 0 {
								kept = append(kept, replacement)
								placed = true
								continue
							}
							if !direct[event] && (len(rest) == 0 || sameMatcher) {
								// 混合组不能改其他插件的匹配条件；条件不同则在末尾独立安装。
								if !sameMatcher {
									group["matcher"] = matcher
								}
								rest = slices.Insert(rest, firstOwned, any(handler))
								placed = true
							}
						}
						if len(rest) == 0 {
							continue
						}
						group["hooks"] = rest
					}
				}
				kept = append(kept, group)
			}
			if replacement != nil && !placed {
				kept = append(kept, replacement)
			}
			events[event] = kept
		}
		root[key] = events
	}
	data, err := json.MarshalIndent(root, "", "  ")
	if err != nil {
		return nil, err
	}
	// 内容没有变化时保留原始格式，让后台同步和安装核验都不重写用户文件。
	var original map[string]any
	if json.Unmarshal(raw, &original) == nil {
		canonical, err := json.MarshalIndent(original, "", "  ")
		if err == nil && bytes.Equal(data, canonical) {
			return raw, nil
		}
	}
	return append(data, '\n'), nil
}

type installJournal struct {
	Path    string `json:"path"`
	Before  []byte `json:"before"`
	After   []byte `json:"after"`
	Existed bool   `json:"existed"`
	State   State  `json:"state"`
}

func recoverInstall(dir string) error {
	file := filepath.Join(dir, "pending.json")
	raw, err := os.ReadFile(file)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return err
	}
	var j installJournal
	if json.Unmarshal(raw, &j) != nil {
		return errors.New("安装恢复记录损坏")
	}
	current, err := os.ReadFile(j.Path)
	if err != nil && !os.IsNotExist(err) {
		return err
	}
	if string(current) != string(j.Before) && string(current) != string(j.After) {
		return errors.New("安装中断后宿主配置被外部修改，请保留 pending.json 并人工合并")
	}
	if j.Existed {
		if err != nil || !bytes.Equal(current, j.Before) {
			err = AtomicFile(j.Path, j.Before, 0600)
		}
	} else {
		err = os.Remove(j.Path)
		if os.IsNotExist(err) {
			err = nil
		}
	}
	if err != nil {
		return err
	}
	if err = AtomicJSON(filepath.Join(dir, "state.json"), j.State); err != nil {
		return err
	}
	return os.Remove(file)
}

func install(c config.Bridge, configPath string, p Package, before, after State) error {
	path := c.Adapters.Managed[p.ID]
	raw, err := os.ReadFile(path)
	existed := err == nil
	if err != nil && !os.IsNotExist(err) {
		return err
	}
	next, err := hookConfig(c, configPath, p, raw)
	if err != nil {
		return err
	}
	installed := after.Installed[p.ID]
	installed.ConfigBefore = raw
	installed.ConfigAfter = next
	after.Installed[p.ID] = installed
	if p.Kind == "opencode-plugin" {
		// 每个宿主进程加载一次当前包。回执由实际 setup 写入，不把安装当成生效。
		statePath, _ := json.Marshal(filepath.Join(c.Adapters.Directory, "state.json"))
		root, _ := json.Marshal(c.Adapters.Directory)
		id, _ := json.Marshal(p.ID)
		loader := fmt.Sprintf(`import { readFileSync, mkdirSync, writeFileSync, renameSync } from "node:fs";
import { join } from "node:path";
import { pathToFileURL } from "node:url";
const root = %s, id = %s;
let state = JSON.parse(readFileSync(%s, "utf8"));
try { state = JSON.parse(readFileSync(join(root, "pending.json"), "utf8")).state; } catch (error) { if (error.code !== "ENOENT") throw error; }
const p = state.installed[id].package;
const entry = join(root, "packages", id, p.version, p.sha256, p.entry);
// Node 按 URL 缓存 ESM 模块：带版本查询串，包升级后的 profile 重组才会真正加载新版本。
const plugin = (await import(pathToFileURL(entry).href + "?v=" + p.sha256)).default;
export default { ...plugin, setup(ctx) {
  const result = plugin.setup(ctx);
  try { const dir = join(root, "runtime"); mkdirSync(dir, {recursive:true});
    const target = join(dir, id + ".json"), tmp = target + "." + process.pid;
    writeFileSync(tmp, JSON.stringify({version:p.version, at:new Date().toISOString()}), {mode:0o600}); renameSync(tmp, target);
  } catch {}
  return result;
}};
`, root, id, statePath)
		if err = AtomicFile(filepath.Join(c.Adapters.Directory, "loaders", p.ID, "index.ts"), []byte(loader), 0600); err != nil {
			return err
		}
	}
	// 配置生成、下载和探测均已结束，仅提交窗口与dispatch互斥。
	unlock, err := lockInstall(c.Adapters.Directory)
	if err != nil {
		return err
	}
	defer unlock()
	latest, readErr := os.ReadFile(path)
	if readErr != nil && !os.IsNotExist(readErr) {
		return readErr
	}
	if !bytes.Equal(latest, raw) {
		return errors.New("生成配置后宿主文件被外部修改，未覆盖")
	}
	journal := filepath.Join(c.Adapters.Directory, "pending.json")
	if err = AtomicJSON(journal, installJournal{Path: path, Before: raw, After: next, Existed: existed, State: before}); err != nil {
		return err
	}
	// 先固定包，再切换配置；重启若发现 journal 则恢复两者。
	if err = AtomicJSON(filepath.Join(c.Adapters.Directory, "state.json"), after); err == nil {
		err = AtomicFile(path, next, 0600)
	}
	if err != nil {
		if recovered := recoverInstall(c.Adapters.Directory); recovered != nil {
			return recovered
		}
		return err
	}
	return os.Remove(journal)
}

// 已授权 managed 范围内核对当前配置，不重新下载或更改同版本包；无变更时不写文件。
func ensureInstalledConfig(c config.Bridge, configPath string, p Package, state *State) error {
	path := c.Adapters.Managed[p.ID]
	raw, err := os.ReadFile(path)
	if err != nil && !os.IsNotExist(err) {
		return err
	}
	next, err := hookConfig(c, configPath, p, raw)
	if err != nil {
		return err
	}
	if string(raw) == string(next) {
		return nil
	}
	before := cloneState(*state)
	return install(c, configPath, p, before, *state)
}

// 向导结束前核对实际宿主文件，而不是把安装状态文件当成已启用证明。
func verifySetupHooks(c config.Bridge, configPath, id string) error {
	state, err := loadState(c.Adapters.Directory)
	if err != nil {
		return err
	}
	p := state.Installed[id].Package
	raw, err := os.ReadFile(c.Adapters.Managed[id])
	if err != nil {
		return err
	}
	next, err := hookConfig(c, configPath, p, raw)
	if err != nil {
		return err
	}
	if string(raw) != string(next) {
		return errors.New("实际宿主配置中缺少当前钩子")
	}
	if p.Control != "" {
		reply, err := control(context.Background(), c, configPath, p, "verify", raw, true)
		if err != nil {
			return err
		}
		if !reply.Enabled {
			return errors.New("宿主钩子总开关已关闭；保留原选择，请在宿主中明确开启")
		}
		return nil
	}
	if p.ConfigStyle == "process-hooks" {
		var root struct {
			Hooks struct {
				Enabled bool `json:"enabled"`
			} `json:"hooks"`
		}
		if json.Unmarshal(raw, &root) != nil || !root.Hooks.Enabled {
			return errors.New("宿主钩子总开关已关闭；保留原选择，请在宿主中明确开启后重新验证")
		}
	}
	return nil
}
