package core

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"regexp"
	"sync"
	"time"

	"golang.org/x/crypto/ssh"
)

func newSSHConfig(path string, users map[string]string) (*ssh.ServerConfig, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	signer, err := ssh.ParsePrivateKey(b)
	if err != nil {
		return nil, err
	}
	c := &ssh.ServerConfig{MaxAuthTries: 4, PublicKeyCallback: func(m ssh.ConnMetadata, key ssh.PublicKey) (*ssh.Permissions, error) {
		if user := users[string(key.Marshal())]; user != "" && user == m.User() {
			return &ssh.Permissions{Extensions: map[string]string{"user": user}}, nil
		}
		return nil, errors.New("unauthorized key")
	}}
	c.AddHostKey(signer)
	return c, nil
}

func (h *host) listenSSH(l net.Listener) error {
	var active sync.WaitGroup
	defer active.Wait()
	connections := make(chan struct{}, cap(h.queue))
	for {
		conn, err := l.Accept()
		if err != nil {
			return err
		}
		select {
		case connections <- struct{}{}:
			active.Add(1)
			go func() {
				defer active.Done()
				defer func() { <-connections }()
				defer conn.Close()
				h.handleSSH(conn)
			}()
		default:
			conn.Close()
		}
	}
}

// Accept the exact command produced by git clone/fetch/push. Never start a
// shell, pass environment variables through, or provide TCP forwarding.
var gitExec = regexp.MustCompile(`^git-(upload|receive)-pack '/?([a-zA-Z0-9_-]+)\.git'$`)

func (h *host) handleSSH(raw net.Conn) {
	raw.SetDeadline(time.Now().Add(10 * time.Second))
	conn, channels, requests, err := ssh.NewServerConn(raw, h.sshConfig)
	if err != nil {
		return
	}
	defer conn.Close()
	go ssh.DiscardRequests(requests)
	for ch := range channels {
		if ch.ChannelType() != "session" {
			ch.Reject(ssh.UnknownChannelType, "only git")
			continue
		}
		stream, reqs, err := ch.Accept()
		if err != nil {
			return
		}
		// Finish the channel first. OpenSSH still sends channel-close and
		// disconnect packets after reading the exit status. Dropping TCP
		// here can make a successful Git push look like a broken pipe.
		defer func() {
			raw.SetDeadline(time.Now().Add(3 * time.Second))
			stream.Close()
			for extra := range channels {
				extra.Reject(ssh.Prohibited, "one Git operation per connection")
			}
		}()
		v2 := false
		for r := range reqs {
			if r.Type == "env" {
				var env struct{ Name, Value string }
				ok := ssh.Unmarshal(r.Payload, &env) == nil && env.Name == "GIT_PROTOCOL" && env.Value == "version=2"
				if ok {
					v2 = true
				}
				r.Reply(ok, nil)
				continue
			}
			var exec struct{ Command string }
			if r.Type != "exec" || ssh.Unmarshal(r.Payload, &exec) != nil {
				r.Reply(false, nil)
				return
			}
			match := gitExec.FindStringSubmatch(exec.Command)
			if match == nil {
				r.Reply(false, nil)
				return
			}
			push, name := match[1] == "receive", match[2]
			op := "fetch"
			if push {
				op = "push"
			}
			repo, ok := h.repos[name]
			if !ok {
				name = ""
			}
			ctx, finish := h.stats.start(context.Background(), "ssh", op, name, nil)
			level := repo.access[conn.Permissions.Extensions["user"]]
			if !ok || level == denied || push && level != canWrite {
				r.Reply(false, nil)
				finish(403)
				return
			}
			raw.SetDeadline(time.Now().Add(3 * time.Minute))
			if !acquireSlot(ctx, h.slots) {
				r.Reply(false, nil)
				finish(503)
				return
			}
			defer func() { <-h.slots }()
			r.Reply(true, nil)
			go ssh.DiscardRequests(reqs)
			code := uint32(0)
			if err := repo.serveSSH(ctx, stream, push, v2 && !push); err != nil {
				code = 1
				finish(500)
			} else {
				finish(200)
			}
			stream.CloseWrite()
			stream.SendRequest("exit-status", false, ssh.Marshal(struct{ Code uint32 }{code}))
			return
		}
		return
	}
}

// receive-pack advertises refs before reading stdin. Interpose on its input
// after Start, validate the complete command list and replay buffered bytes.
func (g gitRepo) serveSSH(parent context.Context, stream ssh.Channel, push, v2 bool) error {
	ctx, cancel := context.WithTimeout(parent, 2*time.Minute)
	defer cancel()
	cmd := g.rpc(ctx, push, false, v2, false)
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return err
	}
	cmd.Stdout = stream
	cmd.Stderr = stream.Stderr()
	if err = cmd.Start(); err != nil {
		stdin.Close()
		return err
	}
	go func() {
		defer stdin.Close()
		if push {
			var prefix bytes.Buffer
			src := io.TeeReader(io.LimitReader(stream, 1<<20), &prefix)
			reader := bufio.NewReader(src)
			// An up-to-date client sends only a flush. Forward exactly
			// that packet without forwarding any additional input.
			if first, err := reader.Peek(4); err == nil && string(first) == "0000" {
				io.WriteString(stdin, "0000")
				return
			}
			if !g.checkUpdates(reader, false) {
				fmt.Fprintln(stream.Stderr(), "GitServer accepts non-deleting branch pushes only")
				return
			}
			io.Copy(stdin, io.LimitReader(io.MultiReader(&prefix, stream), maxPush))
		} else {
			io.Copy(stdin, io.LimitReader(stream, maxNegotiation))
		}
	}()
	return cmd.Wait()
}
