package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"
	"time"

	daednext "daed-next"
	"daed-next/internal/api"
	"daed-next/internal/daemon"
	"daed-next/internal/openclash"
	"daed-next/internal/prober"
)

func main() {
	if len(os.Args) == 2 && (os.Args[1] == "-entry-probe" || os.Args[1] == "-entry-probe-batch") {
		if err := prober.RunEntryWorker(os.Stdin, os.Stdout, os.Args[1] == "-entry-probe-batch"); err != nil {
			log.Fatal(err)
		}
		return
	}
	if len(os.Args) == 2 && os.Args[1] == "-reload-uci" {
		if err := api.RequestUCIReload(); err != nil {
			log.Fatal(err)
		}
		return
	}

	if len(os.Args) == 2 && os.Args[1] == "-install-openwrt-files" {
		if err := daednext.InstallOpenWrtFiles(); err != nil {
			log.Fatal(err)
		}
		return
	}

	if len(os.Args) > 1 && os.Args[1] == "-openclash-rpc" {
		if err := openclash.RPC(os.Args[2:], os.Stdin, os.Stdout); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		return
	}
	listen := flag.String("listen", ":2023", "HTTP listen address (default :2023, compatible with daed)")
	dataDir := flag.String("data", "/etc/dae/daed-next", "Directory for DaeStudio state & snapshots")
	configPath := flag.String("config", "/etc/dae/config.dae", "Target config.dae file path")
	daeBin := flag.String("dae-bin", "dae", "Path or binary name of dae kernel")
	mock := flag.Bool("mock", false, "Force Mock Kernel Mode for preview/testing without root or eBPF")
	bootstrapEnv := flag.Bool("bootstrap-env", false, "Ensure dae init scripts, official dae binary, and GeoData exist, then exit")
	showVersion := flag.Bool("version", false, "Print DaeStudio version and exit")
	flag.Parse()

	if *showVersion {
		fmt.Printf("daed-next version %s\n", daemon.PanelVersion)
		return
	}

	mgr := daemon.NewManager(*daeBin, *configPath, *mock)
	if *bootstrapEnv {
		const bootstrapTimeout = 4 * time.Minute
		ctx, cancel := context.WithTimeout(context.Background(), bootstrapTimeout)
		defer cancel()
		fmt.Println("[自检] 正在检查运行环境，联网补齐最多等待约 4 分钟。")
		done := make(chan struct{})
		stopped := make(chan struct{})
		go func() {
			defer close(stopped)
			start := time.Now()
			ticker := time.NewTicker(5 * time.Second)
			defer ticker.Stop()
			for {
				select {
				case <-done:
					return
				case <-ticker.C:
					step := mgr.CoreInstallStep()
					if step == "" {
						step = "正在检查运行环境或补齐分流库"
					}
					fmt.Printf("[进度] 已等待 %d 秒：%s\n", int(time.Since(start).Seconds()), step)
				}
			}
		}()
		err := mgr.BootstrapEnvironment(ctx)
		close(done)
		<-stopped
		if err != nil {
			if errors.Is(ctx.Err(), context.DeadlineExceeded) {
				fmt.Fprintln(os.Stderr, "[提示] 联网补齐已超时，请检查网络后重试。")
			}
			fmt.Fprintf(os.Stderr, "[提示] 自动补齐运行环境未完全成功: %v\n", err)
			os.Exit(1)
		}
		return
	}

	statePath := filepath.Join(*dataDir, "state.json")
	srv := api.NewServer(statePath, *daeBin, *mock, mgr, daednext.WebFS)

	if err := srv.InitError(); err != nil {
		log.Printf("[ERROR] 状态加载失败，已进入 503 安全保护模式（原文件已保留未覆盖）: %v", err)
	}

	fmt.Printf("============================================================\n")
	fmt.Printf("  DaeStudio (daed-next) %s Ready\n", daemon.PanelVersion)
	address := *listen
	if host, port, err := net.SplitHostPort(address); err == nil && host == "" {
		address = net.JoinHostPort("localhost", port)
	}
	fmt.Printf("  Listen URL  : http://%s\n", address)
	fmt.Printf("  State File  : %s\n", statePath)
	fmt.Printf("  Config File : %s\n", *configPath)
	fmt.Printf("============================================================\n")

	if !*mock {
		if err := srv.ServeUCIReload(); err != nil {
			log.Fatalf("UCI 控制入口: %v", err)
		}
	}
	httpServer := &http.Server{Addr: *listen, Handler: srv.Handler(), ReadHeaderTimeout: 5 * time.Second, IdleTimeout: 60 * time.Second}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	done := make(chan struct{})
	go func() {
		defer close(done)
		srv.RunUsage(ctx)
	}()
	served := make(chan error, 1)
	go func() { served <- httpServer.ListenAndServe() }()
	var err error
	select {
	case err = <-served:
		stop()
	case <-ctx.Done():
		shutdown, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if err = httpServer.Shutdown(shutdown); err != nil {
			log.Printf("关闭面板 HTTP 服务失败: %v", err)
		}
		err = <-served
	}
	<-done
	if err != nil && !errors.Is(err, http.ErrServerClosed) {
		log.Fatalf("server error: %v", err)
	}
}
