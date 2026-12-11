// cmd/mwb/main.go
package main

import (
	"context"
	"flag"
	"fmt"
	"log/slog"
	"net"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"syscall"
	"time"

	"github.com/bketelsen/mwb/internal/clipboard"
	"github.com/bketelsen/mwb/internal/config"
	"github.com/bketelsen/mwb/internal/input"
	"github.com/bketelsen/mwb/internal/network"
	"github.com/bketelsen/mwb/internal/status"
)

func main() {
	configPath := flag.String("config", "", "path to config.toml")
	debug := flag.Bool("debug", false, "enable debug logging")
	flag.Parse()

	level := slog.LevelInfo
	if *debug {
		level = slog.LevelDebug
	}
	slog.SetDefault(slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: level})))

	if *configPath == "" {
		home, _ := os.UserHomeDir()
		*configPath = filepath.Join(home, ".config", "mwb", "config.toml")
	}

	cfg, err := config.Load(*configPath)
	if err != nil {
		fmt.Fprintf(os.Stderr, "error: %v\n", err)
		fmt.Fprintf(os.Stderr, "\nCreate config at %s with:\n\n", *configPath)
		fmt.Fprintf(os.Stderr, "  host = \"192.168.1.100\"\n  key = \"YourSecurityKey\"\n  name = \"linux\"\n\n")
		os.Exit(1)
	}

	slog.Debug("debug logging enabled")
	slog.Info("mwb starting", "host", cfg.Host, "port", cfg.MessagePort(), "name", cfg.Name)

	mouse, err := input.CreateVirtualMouse("mwb-mouse")
	if err != nil {
		fmt.Fprintf(os.Stderr, "error creating virtual mouse: %v\n", err)
		fmt.Fprintf(os.Stderr, "Ensure your user is in the 'input' group: sudo usermod -aG input $USER\n")
		os.Exit(1)
	}
	defer func() { _ = mouse.Close() }()

	keyboard, err := input.CreateVirtualKeyboard("mwb-keyboard")
	if err != nil {
		fmt.Fprintf(os.Stderr, "error creating virtual keyboard: %v\n", err)
		os.Exit(1)
	}
	defer func() { _ = keyboard.Close() }()

	slog.Info("virtual input devices created")

	if !input.AccessibilityTrusted() {
		// Exit once permission is granted so the launch agent restarts mwb
		// with input working, without the user having to restart it.
		go func() {
			for range time.Tick(3 * time.Second) {
				if input.AccessibilityTrusted() {
					slog.Info("Accessibility permission granted, restarting")
					os.Exit(1)
				}
			}
		}()
	}

	handler := &network.Handler{
		Mouse:    mouse,
		Keyboard: keyboard,
	}

	var clip *clipboard.Local
	if cfg.ShareClipboard() {
		if clip, err = clipboard.NewLocal(); err != nil {
			slog.Warn("clipboard sharing disabled", "err", err)
		} else {
			handler.Clipboard = clip
		}
	}

	// Files are pulled and pushed by the peer connecting to our clipboard
	// port, which only works when it can reach us, as in listen mode.
	st := &status.Writer{Path: status.DefaultPath()}
	st.SetState(status.Waiting, "")
	defer st.SetState(status.Stopped, "")

	var files *network.Files
	if clip != nil && cfg.Listen {
		home, _ := os.UserHomeDir()
		files = &network.Files{
			Key:  cfg.Key,
			Dir:  filepath.Join(home, "Downloads", "MWB"),
			Sink: clip,
			OnReceived: func(path string) {
				st.FileTransferred("received", path)
				notifyReceived(path)
			},
			OnSent: func(path string) { st.FileTransferred("sent", path) },
		}
		handler.Files = files
	}

	// serve runs one connection, sharing what is copied locally with the peer
	// while it is up.
	serve := func(conn *network.Conn) error {
		st.SetState(status.Connected, conn.RemoteName)
		defer st.SetState(status.Waiting, "")
		if files != nil {
			files.Attach(conn)
			defer files.Detach(conn)
		}
		if clip != nil {
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			go clip.Watch(ctx, 500*time.Millisecond, func(c clipboard.Content) {
				if len(c.Files) > 0 {
					if files == nil {
						return
					}
					if err := files.Offer(c.Files[0]); err != nil {
						slog.Warn("could not offer copied file", "err", err)
						return
					}
					slog.Info("file copied, offered to peer", "path", c.Files[0])
					return
				}
				if files != nil {
					files.ClearOffer()
				}
				if err := network.SendClipboardText(conn, c.Text); err != nil {
					slog.Warn("could not send clipboard", "err", err)
					return
				}
				slog.Info("clipboard text sent", "chars", len([]rune(c.Text)))
			})
		}
		defer handler.ReleaseHeld()
		return network.ReceiveLoop(conn, handler)
	}

	sigCh := make(chan os.Signal, 1)
	signal.Notify(sigCh, syscall.SIGINT, syscall.SIGTERM)

	if cfg.Listen {
		addr := fmt.Sprintf(":%d", cfg.MessagePort())
		ln, err := net.Listen("tcp", addr)
		if err != nil {
			fmt.Fprintf(os.Stderr, "error listening on %s: %v\n", addr, err)
			os.Exit(1)
		}
		slog.Info("listening", "addr", addr, "allowed", cfg.Host)
		if files != nil {
			clipAddr := fmt.Sprintf(":%d", cfg.Port)
			cln, err := net.Listen("tcp", clipAddr)
			if err != nil {
				slog.Warn("file transfer disabled", "err", err)
				handler.Files, files = nil, nil
			} else {
				slog.Info("listening for file transfers", "addr", clipAddr)
				go func() {
					if err := files.Serve(cln, cfg.Host); err != nil {
						slog.Error("file transfer server stopped", "err", err)
					}
				}()
			}
		}
		go func() {
			for {
				conn, err := network.Listen(ln, cfg.Host, cfg.Key, cfg.Name)
				if err != nil {
					slog.Error("listen failed", "err", err)
					time.Sleep(time.Second)
					continue
				}
				slog.Info("connected", "remote", conn.RemoteName)
				if err := serve(conn); err != nil {
					slog.Error("receive loop error", "err", err)
				}
				_ = conn.Close()
				slog.Info("disconnected, waiting for reconnect")
			}
		}()
		sig := <-sigCh
		slog.Info("shutting down", "signal", sig)
		return
	}

	go func() {
		backoff := 1 * time.Second
		maxBackoff := 30 * time.Second

		for {
			addr := fmt.Sprintf("%s:%d", cfg.Host, cfg.MessagePort())
			slog.Info("connecting", "addr", addr)

			conn, err := network.Connect(addr, cfg.Key, cfg.Name, 10*time.Second)
			if err != nil {
				slog.Error("connection failed", "err", err, "retry_in", backoff)
				time.Sleep(backoff)
				backoff = min(backoff*2, maxBackoff)
				continue
			}

			slog.Info("connected", "remote", conn.RemoteName)
			backoff = 1 * time.Second

			if err := serve(conn); err != nil {
				slog.Error("receive loop error", "err", err)
			}

			_ = conn.Close()
			slog.Info("disconnected, will reconnect", "in", backoff)
			time.Sleep(backoff)
		}
	}()

	sig := <-sigCh
	slog.Info("shutting down", "signal", sig)
}

// notifyReceived shows a notification for a file received from the peer.
func notifyReceived(path string) {
	_ = exec.Command("osascript",
		"-e", "on run argv",
		"-e", `display notification ("Saved to Downloads/MWB and copied: " & item 1 of argv) with title "Mouse Without Borders"`,
		"-e", "end run",
		filepath.Base(path)).Run()
}
