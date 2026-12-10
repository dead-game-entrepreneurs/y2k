// Package app owns the configured listeners and authenticated sessions.
package app

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/netip"
	"sync"
	"time"

	"github.com/dead-game-entrepreneurs/y2k/internal/game"
	"github.com/dead-game-entrepreneurs/y2k/internal/protocol/vc"
	"github.com/dead-game-entrepreneurs/y2k/internal/storage"
)

const (
	maxSessions      = 16
	maxNotifications = 32
	writeTimeout     = 5 * time.Second
	loginTimeout     = 20 * time.Second
	idleTimeout      = 90 * time.Second
	accountTimeout   = 5 * time.Second
)

func Run(ctx context.Context, cfg Config, log *slog.Logger) error {
	var accounts vc.AccountStore = storage.TestAccounts(cfg.Accounts)
	services := game.Services{Profiles: &storage.MemoryProfiles{}}
	if cfg.DatabaseURL != "" {
		dbCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
		db, err := storage.OpenPostgres(dbCtx, cfg.DatabaseURL, cfg.Game.TitleID, cfg.Accounts)
		cancel()
		if err != nil {
			return err
		}
		defer db.Close()
		accounts = db
		services = game.Services{Profiles: db, Social: db, Rankings: db, Mailbox: db, Feedback: db}
		log.Info("PostgreSQL account store ready", "game", cfg.Game.Key)
	}
	if cfg.RelayIP.IsValid() {
		serveRelay, err := cfg.Game.OpenRelay(game.RelayConfig{
			Bind: cfg.Listen.Addr(), Public: cfg.RelayIP, MaskSync: cfg.RelayMaskSync,
			CaptureDir: cfg.RelayCaptureDir, Adaptive: cfg.RelayAdaptive, Log: log,
		})
		if err != nil {
			return fmt.Errorf("open relay: %w", err)
		}
		go func() {
			if err := serveRelay(ctx); err != nil {
				log.Error("relay stopped", "err", err)
			}
		}()
	}
	// The HTTP listener opens after migrations, so /healthz means ready.
	if cfg.HTTPListen.IsValid() {
		httpListener, err := net.Listen("tcp4", cfg.HTTPListen.String())
		if err != nil {
			return fmt.Errorf("open HTTP listener: %w", err)
		}
		log.Info("HTTP listening", "addr", httpListener.Addr())
		httpDone := make(chan struct{})
		defer func() { <-httpDone }()
		httpCtx, stopHTTP := context.WithCancel(ctx)
		defer stopHTTP()
		go func() {
			defer close(httpDone)
			serveHTTP(httpCtx, httpListener, HTTPHandler(cfg.Game), log)
		}()
	}
	listener, err := net.Listen("tcp4", cfg.Listen.String())
	if err != nil {
		return err
	}
	log.Info("listening", "addr", listener.Addr(), "game", cfg.Game.Key, "hostname", cfg.Game.Hostname)
	return serve(ctx, listener, cfg, accounts, services, log)
}

func serve(ctx context.Context, listener net.Listener, cfg Config, accounts vc.AccountStore, services game.Services, log *slog.Logger) error {
	ctx, cancel := context.WithCancel(ctx)
	stop := context.AfterFunc(ctx, func() { listener.Close() })
	var sessions sync.WaitGroup
	defer func() {
		cancel()
		stop()
		listener.Close()
		sessions.Wait()
	}()

	active := make(chan struct{}, maxSessions)
	for {
		conn, err := listener.Accept()
		if err != nil {
			if ctx.Err() != nil {
				return nil
			}
			return err
		}
		select {
		case active <- struct{}{}:
			sessions.Add(1)
			go func() {
				defer sessions.Done()
				defer func() { <-active }()
				defer conn.Close()
				stop := context.AfterFunc(ctx, func() { conn.Close() })
				defer stop()
				peerLog := log.With("peer", conn.RemoteAddr())
				peerLog.Info("TCP connection")
				if err := session(ctx, conn, cfg, accounts, services, peerLog); err != nil && ctx.Err() == nil && !errors.Is(err, io.EOF) {
					peerLog.Info("closing connection", "err", err)
				}
			}()
		default:
			conn.Close()
		}
	}
}

func session(ctx context.Context, conn net.Conn, cfg Config, accounts vc.AccountStore, services game.Services, log *slog.Logger) error {
	if err := conn.SetWriteDeadline(time.Now().Add(writeTimeout)); err != nil {
		return err
	}
	control, err := vc.AcceptControl(conn, cfg.Material.GreetingKey)
	if err != nil {
		return err
	}
	var writeMu sync.Mutex
	write := func(frame vc.Frame) error {
		writeMu.Lock()
		defer writeMu.Unlock()
		if err := conn.SetWriteDeadline(time.Now().Add(writeTimeout)); err != nil {
			return err
		}
		if err := control.WriteFrame(frame); err != nil {
			return err
		}
		log.Info("TX", "title", frame.Title, "opcode", fmt.Sprintf("0x%02x", frame.Opcode), "bytes", len(frame.Payload))
		return nil
	}

	done := make(chan struct{})
	defer close(done)
	notifications := make(chan vc.Frame, maxNotifications)
	notify := func(frame vc.Frame) {
		frame.Title = cfg.Game.TitleID
		select {
		case <-done:
		case notifications <- frame:
		default:
			_ = conn.Close() // Drop the connection if its client stopped reading.
		}
	}
	go func() {
		for {
			select {
			case <-done:
				return
			case frame := <-notifications:
				if err := write(frame); err != nil {
					_ = conn.Close()
					return
				}
			}
		}
	}()

	login := vc.NewLogin(accounts, cfg.Material.PasswordSalt, cfg.Game.Version)
	var peerIP netip.Addr
	if peer, ok := conn.RemoteAddr().(*net.TCPAddr); ok {
		peerIP = peer.AddrPort().Addr().Unmap()
	}
	var titleSession game.Session
	openSession := func(player vc.Player) game.Session {
		if titleSession == nil {
			endpoint := game.Endpoint{Public: peerIP, LAN: login.LocalIP()}
			titleSession = cfg.Game.OpenSession(player, endpoint, notify, services)
		}
		return titleSession
	}
	defer func() {
		if titleSession != nil {
			titleSession.Close()
		}
	}()
	for {
		player, authenticated := login.Player()
		timeout := loginTimeout
		if authenticated {
			timeout = idleTimeout
		}
		if err := conn.SetReadDeadline(time.Now().Add(timeout)); err != nil {
			return err
		}
		frame, err := control.ReadFrame()
		if err != nil {
			return err
		}
		if frame.Title != cfg.Game.TitleID {
			return fmt.Errorf("unexpected title ID %d", frame.Title)
		}
		log.Info("RX", "title", frame.Title, "opcode", fmt.Sprintf("0x%02x", frame.Opcode), "bytes", len(frame.Payload))

		opcode := frame.ReplyOpcode()
		var bodies [][]byte
		switch {
		case frame.Opcode == vc.LoginRequest || frame.Opcode == vc.RegisterRequest || frame.Opcode == vc.ProofRequest:
			authCtx, cancel := context.WithTimeout(ctx, accountTimeout)
			reply, body, err := login.Handle(authCtx, frame.Opcode, frame.Payload)
			cancel()
			if err != nil {
				return err
			}
			opcode, bodies = reply, [][]byte{body}
			if reply == 0x81 || reply == 0x82 {
				_, accepted := login.Player()
				log.Info("account result", "accepted", accepted, "lan", login.LocalIP())
			}
		case !authenticated:
			return errors.New("request before login")
		case frame.Opcode == 0x04:
			return nil
		case frame.Opcode == 0x7e && len(frame.Payload) == 0:
			bodies = [][]byte{nil} // 0xfe keepalive acknowledgement
		case frame.Opcode == 0x08:
			// u32 presence flags, sent without a reply
			if presence, ok := openSession(player).(game.PresenceSession); ok && len(frame.Payload) == 4 {
				presence.Presence(binary.LittleEndian.Uint32(frame.Payload))
			}
			continue
		case frame.Opcode == 0x09:
			continue
		default:
			requestCtx, cancel := context.WithTimeout(ctx, accountTimeout)
			bodies = openSession(player).Replies(requestCtx, frame)
			cancel()
			if bodies == nil {
				log.Info("unsupported opcode", "opcode", fmt.Sprintf("0x%02x", frame.Opcode))
				continue
			}
		}
		for _, body := range bodies {
			if err := write(vc.Frame{Opcode: opcode, Title: frame.Title, Token: frame.Token, Payload: body}); err != nil {
				return err
			}
		}
	}
}
