// Package remotetest provides an in-process SSH/SFTP server for tests.
package remotetest

import (
	"crypto/ed25519"
	"crypto/rand"
	"errors"
	"net"
	"strconv"
	"sync/atomic"
	"testing"

	"github.com/pkg/sftp"
	"golang.org/x/crypto/ssh"
)

// Server is an SSH server exposing an in-memory SFTP tree.
type Server struct {
	Addr    string
	Port    int
	HostKey ssh.PublicKey

	// Authorized, when set, is the only public key accepted; nil accepts any key.
	Authorized atomic.Pointer[ssh.PublicKey]
	// Stall makes the server accept auth but never answer the sftp subsystem.
	Stall atomic.Bool

	authAttempts atomic.Int32
}

// AuthAttempts is how many times a client offered a credential.
func (s *Server) AuthAttempts() int { return int(s.authAttempts.Load()) }

// Start launches a server on 127.0.0.1 that is closed when t ends.
func Start(t testing.TB) *Server {
	t.Helper()
	_, hostPriv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	hostSigner, _ := ssh.NewSignerFromKey(hostPriv)
	s := &Server{HostKey: hostSigner.PublicKey()}

	cfg := &ssh.ServerConfig{
		PublicKeyCallback: func(_ ssh.ConnMetadata, k ssh.PublicKey) (*ssh.Permissions, error) {
			s.authAttempts.Add(1)
			if want := s.Authorized.Load(); want != nil && string((*want).Marshal()) != string(k.Marshal()) {
				return nil, errors.New("denied")
			}
			return nil, nil
		},
		PasswordCallback: func(_ ssh.ConnMetadata, _ []byte) (*ssh.Permissions, error) {
			s.authAttempts.Add(1)
			return nil, errors.New("denied")
		},
	}
	cfg.AddHostKey(hostSigner)

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ln.Close() })
	s.Addr = ln.Addr().String()
	_, p, _ := net.SplitHostPort(s.Addr)
	s.Port, _ = strconv.Atoi(p)

	handlers := sftp.InMemHandler()
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go s.serve(c, cfg, handlers)
		}
	}()
	return s
}

func (s *Server) serve(c net.Conn, cfg *ssh.ServerConfig, h sftp.Handlers) {
	defer c.Close()
	_, chans, reqs, err := ssh.NewServerConn(c, cfg)
	if err != nil {
		return
	}
	go ssh.DiscardRequests(reqs)
	for nc := range chans {
		if nc.ChannelType() != "session" {
			_ = nc.Reject(ssh.UnknownChannelType, "")
			continue
		}
		ch, in, err := nc.Accept()
		if err != nil {
			return
		}
		go func() {
			for r := range in {
				if s.Stall.Load() {
					continue
				}
				ok := r.Type == "subsystem" && len(r.Payload) > 4 && string(r.Payload[4:]) == "sftp"
				_ = r.Reply(ok, nil)
				if ok {
					go ssh.DiscardRequests(in)
					srv := sftp.NewRequestServer(ch, h)
					_ = srv.Serve()
					_ = srv.Close()
					return
				}
			}
		}()
	}
}
