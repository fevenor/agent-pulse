package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/signal"
	"path/filepath"
	"sync"
	"syscall"
	"time"

	"agent-pulse/internal/adapters"
	"agent-pulse/internal/bridge"
	"agent-pulse/internal/clientconfig"
	"agent-pulse/internal/config"
	"agent-pulse/internal/localipc"
	"agent-pulse/internal/transport"
	"agent-pulse/protocol"
)

func main() {
	if err := run(); err != nil {
		slog.Error("Bridge 操作失败", "原因", err)
		var partial *adapters.SetupIncompleteError
		if errors.As(err, &partial) {
			os.Exit(3)
		}
		os.Exit(1)
	}
}
func run() error {
	if len(os.Args) < 2 || os.Args[1] == "help" || os.Args[1] == "--help" || os.Args[1] == "-h" {
		printHelp(os.Stdout)
		return nil
	}
	fs := flag.NewFlagSet(os.Args[1], flag.ContinueOnError)
	switch os.Args[1] {
	case "version", "--version":
		asJSON := fs.Bool("json", false, "输出版本、提交、平台及摘要的JSON")
		if err := fs.Parse(os.Args[2:]); err != nil {
			return err
		}
		if fs.NArg() != 0 {
			return errors.New("版本查询不接受位置参数")
		}
		return printVersion(os.Stdout, *asJSON)
	case "setup":
		force := fs.Bool("force-sync", false, "绕过清单检查最小间隔")
		path := fs.String("config", defaultConfigPath(), "Bridge YAML 配置路径")
		if err := fs.Parse(os.Args[2:]); err != nil {
			return err
		}
		return adapters.SetupInteractive(context.Background(), *path, os.Stdin, os.Stdout, *force)
	case "check-config":
		path := fs.String("config", defaultConfigPath(), "Bridge YAML 配置路径")
		if err := fs.Parse(os.Args[2:]); err != nil {
			return err
		}
		c, err := config.LoadBridge(*path)
		if err != nil {
			return err
		}
		fmt.Println(c.Listen)
		return nil
	case "health":
		path := fs.String("config", defaultConfigPath(), "Bridge配置")
		address := fs.String("address", "", "已解析的本机IPC地址")
		if err := fs.Parse(os.Args[2:]); err != nil {
			return err
		}
		if *address == "" {
			c, err := config.LoadBridge(*path)
			if err != nil {
				return err
			}
			*address = c.Listen
		}
		client, err := localipc.Client(*address, 300*time.Millisecond)
		if err != nil {
			return err
		}
		var health map[string]any
		status, err := transport.Request(context.Background(), client, localipc.BaseURL, "", "GET", "/healthz", nil, &health)
		if err != nil {
			return err
		}
		if status != 200 || health["status"] != "ok" {
			return errors.New("本机接入健康检查失败")
		}
		return json.NewEncoder(os.Stdout).Encode(health)
	case "dispatch":
		reply := map[string]any{}
		defer func() { _ = json.NewEncoder(os.Stdout).Encode(reply) }()
		path := fs.String("config", defaultConfigPath(), "Bridge 配置")
		id := fs.String("adapter", "", "适配器 ID")
		hook := fs.String("hook", "", "原生事件名")
		if err := fs.Parse(os.Args[2:]); err != nil {
			return nil
		}
		c, err := config.LoadBridge(*path)
		if err != nil {
			slog.Warn("hook 未递交：配置不可用")
			return nil
		}
		input, err := io.ReadAll(io.LimitReader(os.Stdin, protocol.MaxHookBytes+1))
		if err != nil || len(input) > protocol.MaxHookBytes {
			slog.Warn("hook 未递交：输入超限")
			return nil
		}
		output, err := adapters.Dispatch(context.Background(), c, *id, *hook, input)
		if err == nil {
			var result protocol.AdapterResult
			if err = json.Unmarshal(output, &result); err == nil {
				if len(result.Reply) == 1 {
					if decision, ok := result.Reply["decision"].(string); ok && (decision == "allow" || decision == "stop") {
						reply = result.Reply
					}
				}

				if result.Event != nil {
					if err = result.Event.Validate(); err == nil {
						err = bridge.EmitWithIdentity(context.Background(), c.Listen, *result.Event, result.Identity, result.TurnID)
					}
				}
				if result.Observation != nil {
					if observationErr := bridge.RegisterObservation(context.Background(), c.Listen, protocol.LocalObservation{Adapter: *id, Observation: *result.Observation}); observationErr != nil {
						slog.Warn("本轮终态未登记，请检查Bridge")
					}
				}
			}
		}
		if err != nil {
			slog.Warn("hook 未递交，请检查 Bridge 或适配包")
		}
		return nil
	case "sync-adapters":
		force := fs.Bool("force-sync", false, "绕过清单检查最小间隔")
		path := fs.String("config", defaultConfigPath(), "Bridge 配置")
		if err := fs.Parse(os.Args[2:]); err != nil {
			return err
		}
		c, err := config.LoadBridge(*path)
		if err != nil {
			return err
		}
		resolved, err := clientconfig.Resolve(context.Background(), c, *path)
		if err != nil {
			slog.Warn("Hub 客户端配置读取失败，将使用本地可用配置", "原因", err)
		}
		return adapters.SyncWithOptions(context.Background(), resolved, *path, *force)
	case "emit":
		address := fs.String("address", "", "本机IPC地址（使用check-config获取）")
		if err := fs.Parse(os.Args[2:]); err != nil {
			return err
		}
		data, err := io.ReadAll(io.LimitReader(os.Stdin, protocol.MaxEventBytes+1))
		if err != nil {
			return err
		}
		if len(data) > protocol.MaxEventBytes {
			return fmt.Errorf("事件超过 64 KiB")
		}
		var e protocol.Event
		if err = json.Unmarshal(data, &e); err != nil {
			return fmt.Errorf("stdin 必须为事件 JSON")
		}
		return bridge.Emit(context.Background(), *address, e)
	case "serve":
		path := fs.String("config", defaultConfigPath(), "YAML 配置文件路径")
		if err := fs.Parse(os.Args[2:]); err != nil {
			return err
		}
		c, err := config.LoadBridge(*path)
		if err != nil {
			return err
		}
		absolutePath, err := filepath.Abs(*path)
		if err != nil {
			return err
		}
		ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
		defer cancel()
		return serveBridge(ctx, c, absolutePath)

	default:
		printHelp(os.Stderr)
		return fmt.Errorf("未知命令：%s", os.Args[1])
	}
}

// 本机监听先就绪；远程发现和适配准备均不阻塞 Tray 启动。
func serveBridge(ctx context.Context, original config.Bridge, path string) error {
	c, err := clientconfig.Cached(original, path)
	if err != nil {
		slog.Warn("Hub 客户端缓存不可用，将使用本地配置", "原因", err)
	}
	listener, err := localipc.Listen(c.Listen)
	if err != nil {
		return err
	}
	b := bridge.New(c)
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	var wg sync.WaitGroup
	wg.Add(3)
	go func() { defer wg.Done(); b.Run(ctx) }()
	go func() { defer wg.Done(); adapters.Run(ctx, original, path, b.ConnectionChanges()) }()
	go func() {
		defer wg.Done()
		retry := time.Second
		for ctx.Err() == nil {
			resolved, err := clientconfig.Refresh(ctx, original, path)
			if err == nil {
				b.SetRelay(resolved.RelayURL, resolved.RelayToken)
				return
			}
			slog.Warn("Hub 客户端配置暂不可用，稍后重试", "原因", err)
			timer := time.NewTimer(retry)
			select {
			case <-ctx.Done():
				timer.Stop()
				return
			case <-timer.C:
			}
			retry = min(retry*2, 30*time.Second)
		}
	}()
	slog.Info("Bridge 已启动", "listen", c.Listen, "source_id", c.SourceID)
	err = transport.ServeListener(ctx, listener, b.Handler())
	cancel()
	wg.Wait()
	return err
}

func defaultConfigPath() string {
	home, err := os.UserHomeDir()
	if err != nil {
		return "bridge.yaml"
	}
	return filepath.Join(home, ".config", "agent-pulse", "bridge.yaml")
}
func printHelp(w io.Writer) {
	fmt.Fprintln(w, `AgentPulse Bridge：将本机 Agent 事件发送到 Hub。

用法：
  agent-pulse-bridge version [--json]          查询当前二进制版本、提交及摘要；也支持 --version
  agent-pulse-bridge setup [--config 路径] [--force-sync]       扫描已安装 Agent 并交互配置钩子
  agent-pulse-bridge check-config [--config 路径] 验证配置并输出本机IPC地址
  agent-pulse-bridge health [--config 路径]      通过本机IPC检查健康与待发队列
  agent-pulse-bridge serve [--config 路径]       启动 Bridge 服务
  agent-pulse-bridge sync-adapters [--config 路径] [--force-sync] 手动检查并更新适配包
  agent-pulse-bridge emit --address IPC地址   从标准输入发送事件 JSON

setup 会逐个询问是否启用或禁用支持的 Agent，只修改所选 Agent 配置。
配置结束后会显示各 Agent 的名称、版本和配置路径；仅本次启用的 Codex CLI 需要在 /hooks 中额外审核信任。
Relay 地址、令牌和适配包发布公钥默认从 Hub 的认证接口获取；首次直连指定 Hub 获取的发布公钥会按 Hub 地址与主机指纹固定保存；公钥发生变化时需人工核实。也可在 YAML 手动填写 adapters.public_key 覆盖公钥来源。
用户安装：bash scripts/install/bridge.sh --setup（自动下载预构建并校验，无需编译器）。
指定发布版本：增加 --version v版本；本地测试预构建：--version v版本 --file 文件 --sha256 摘要。`)
}
