package main

import (
	"bufio"
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"syscall"
	"time"

	"dev.09a.aiying/internal/aiying"
	"dev.09a.aiying/internal/fbz"
	"dev.09a.aiying/internal/logx"
	"dev.09a.aiying/internal/service"
	"dev.09a.aiying/internal/store"
)

const version = "0.1.0"

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := run(ctx, os.Args[1:]); err != nil && !errors.Is(err, flag.ErrHelp) {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func run(ctx context.Context, args []string) error {
	if len(args) == 0 {
		return serve(ctx)
	}
	switch args[0] {
	case "serve":
		if len(args) != 1 {
			return errors.New("usage: fbz-aiying serve")
		}
		return serve(ctx)
	case "import-session":
		return importSession(ctx, args[1:])
	case "login":
		return login(ctx, args[1:])
	case "version", "--version":
		fmt.Printf("fbz-aiying %s (%s %s/%s)\n", version, runtime.Version(), runtime.GOOS, runtime.GOARCH)
		return nil
	case "help", "--help", "-h":
		fmt.Fprintln(os.Stdout, "usage: fbz-aiying [serve | import-session --file PATH | login | version]")
		return nil
	default:
		return errors.New("usage: fbz-aiying [serve | import-session --file PATH | login | version]")
	}
}

func serve(ctx context.Context) error {
	bind, err := fbz.EnsureLoopback(os.Getenv("FBZ_PLUGIN_BIND"))
	if err != nil {
		return err
	}
	pluginSecret := strings.TrimSpace(os.Getenv("FBZ_PLUGIN_SECRET"))
	sigSecret := strings.TrimSpace(os.Getenv("PLUGIN_SECRET_KEY"))
	if sigSecret == "" {
		sigSecret = pluginSecret
	}
	allowInsecure := strings.EqualFold(strings.TrimSpace(os.Getenv("FBZ_ALLOW_INSECURE_LOCAL_NO_AUTH")), "true")
	if pluginSecret == "" && sigSecret == "" && !allowInsecure {
		return errors.New("请配置 FBZ_PLUGIN_SECRET 或 PLUGIN_SECRET_KEY（本机无鉴权调试需显式设置 FBZ_ALLOW_INSECURE_LOCAL_NO_AUTH=true）")
	}

	dir := os.Getenv("FBZ_PLUGIN_DATA_DIR")
	if dir == "" {
		base, err := os.UserConfigDir()
		if err != nil {
			return errors.New("请设置 FBZ_PLUGIN_DATA_DIR")
		}
		dir = filepath.Join(base, fbz.PluginID)
	}
	listener, err := net.Listen("tcp", bind)
	if err != nil {
		return err
	}
	defer listener.Close()

	db, err := store.Open(dir)
	if err != nil {
		return err
	}
	defer db.Close()
	logger := logx.New(logx.Options{Writer: os.Stderr})
	svc, err := service.New(ctx, db, logger)
	if err != nil {
		return err
	}
	defer svc.Close()

	server := &http.Server{
		Handler: fbz.NewServer(fbz.ServerOptions{
			PluginSecret:        pluginSecret,
			SigSecret:           sigSecret,
			HostBaseURL:         os.Getenv("FBZ_HOST_BASE_URL"),
			AllowInsecureNoAuth: allowInsecure,
		}, svc.Handle),
		ReadHeaderTimeout: 5 * time.Second, ReadTimeout: 10 * time.Second, WriteTimeout: 35 * time.Second, IdleTimeout: 30 * time.Second,
		BaseContext: func(net.Listener) context.Context { return ctx },
	}
	finished := make(chan struct{})
	defer close(finished)
	shutdownResult := make(chan error, 1)
	go func() {
		select {
		case <-finished:
		case <-ctx.Done():
			shutdown, cancel := context.WithTimeout(context.Background(), 8*time.Second)
			defer cancel()
			err := server.Shutdown(shutdown)
			if err != nil {
				_ = server.Close()
			}
			shutdownResult <- err
		}
	}()
	fmt.Fprintln(os.Stderr, "fbz-aiying listening on", listener.Addr())
	if err := server.Serve(listener); !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	return <-shutdownResult
}

func importSession(ctx context.Context, args []string) error {
	fs := flag.NewFlagSet("import-session", flag.ContinueOnError)
	file := fs.String("file", "", "Telethon .session 文件")
	apiID := fs.Int64("api-id", 0, "可选的 Telegram API ID")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() != 0 || *file == "" || *apiID < 0 || *apiID > 1<<31-1 {
		return errors.New("usage: fbz-aiying import-session --file PATH [--api-id ID]")
	}
	path, err := filepath.Abs(*file)
	if err != nil {
		return aiying.ErrSession
	}
	session, err := aiying.ImportSQLite(ctx, filepath.Dir(path), path, int32(*apiID))
	if err != nil {
		return err
	}
	fmt.Fprintln(os.Stdout, session)
	return nil
}

var (
	phoneFormat = regexp.MustCompile(`^\+[1-9][0-9]{6,14}$`)
	otpFormat   = regexp.MustCompile(`^[0-9]{4,8}$`)
)

func login(ctx context.Context, args []string) error {
	fs := flag.NewFlagSet("login", flag.ContinueOnError)
	id := fs.Int64("api-id", 0, "Telegram API ID")
	hash := fs.String("api-hash", "", "Telegram API Hash")
	phone := fs.String("phone", "", "Telegram 手机号，含国际区号")
	proxy := fs.String("proxy", "", "HTTP、SOCKS5 或 direct")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() != 0 {
		return errors.New("unexpected login arguments")
	}
	reader := bufio.NewReader(os.Stdin)
	var err error
	if *id == 0 {
		value, err := readLine(ctx, reader, "Telegram API ID", false)
		if err != nil {
			return err
		}
		*id, err = strconv.ParseInt(value, 10, 32)
		if err != nil {
			return errors.New("Telegram API ID 无效")
		}
	}
	if *hash == "" {
		*hash, err = readLine(ctx, reader, "Telegram API Hash", true)
		if err != nil {
			return err
		}
	}
	if *phone == "" {
		*phone, err = readLine(ctx, reader, "Telegram 手机号（含国际区号）", true)
		if err != nil {
			return err
		}
	}
	if *id <= 0 || *id > 1<<31-1 || strings.TrimSpace(*hash) == "" || !phoneFormat.MatchString(*phone) || !aiying.ValidateProxy(*proxy) {
		return errors.New("Telegram API ID、API Hash、手机号或代理无效")
	}
	cfg := aiying.Config{AppID: int32(*id), AppHash: *hash, Proxy: *proxy}
	challenge, err := aiying.SendCode(ctx, cfg, *phone)
	if err != nil {
		return err
	}
	verify, cancel := context.WithTimeout(ctx, 5*time.Minute)
	defer cancel()
	code, err := readLine(verify, reader, "Telegram 验证码", true)
	if err != nil {
		return err
	}
	if !otpFormat.MatchString(code) {
		return errors.New("Telegram 验证码须为 4 至 8 位数字")
	}
	session, err := aiying.VerifyCode(verify, cfg, *phone, code, "", &challenge)
	if errors.Is(err, aiying.ErrPasswordRequired) {
		password, e := readLine(verify, reader, "Telegram 两步验证密码", true)
		if e != nil {
			return e
		}
		session, err = aiying.VerifyCode(verify, cfg, *phone, code, password, &challenge)
	}
	if err != nil {
		return err
	}
	fmt.Fprintln(os.Stdout, session)
	return nil
}

func readLine(ctx context.Context, reader *bufio.Reader, name string, hidden bool) (string, error) {
	if info, err := os.Stdin.Stat(); err == nil && hidden && info.Mode()&os.ModeCharDevice != 0 {
		original := exec.Command("stty", "-g")
		original.Stdin = os.Stdin
		mode, err := original.Output()
		if err != nil {
			return "", errors.New("无法关闭终端回显")
		}
		disable := exec.Command("stty", "-echo")
		disable.Stdin = os.Stdin
		if err := disable.Run(); err != nil {
			return "", errors.New("无法关闭终端回显")
		}
		defer func() {
			restore := exec.Command("stty", strings.TrimSpace(string(mode)))
			restore.Stdin = os.Stdin
			_ = restore.Run()
			fmt.Fprintln(os.Stderr)
		}()
	}
	fmt.Fprint(os.Stderr, name+"：")
	type lineResult struct {
		value string
		err   error
	}
	result := make(chan lineResult, 1)
	go func() {
		value, err := reader.ReadString('\n')
		if errors.Is(err, io.EOF) && value != "" {
			err = nil
		}
		result <- lineResult{value: strings.TrimRight(value, "\r\n"), err: err}
	}()
	select {
	case v := <-result:
		return v.value, v.err
	case <-ctx.Done():
		return "", ctx.Err()
	}
}
