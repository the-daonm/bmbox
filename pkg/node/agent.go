package node

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"os"
	"strings"
	"time"
)

// Status is what the control socket reports.
type Status struct {
	Power string `json:"power"`
}

// Run serves the node until ctx is done, then powers it off.
func Run(ctx context.Context, c Config) error {
	m, err := NewMachine(c)
	if err != nil {
		return err
	}
	defer m.Close()

	errs := make(chan error, 2)
	serve := func(name string, l net.Listener, h http.Handler) func() {
		srv := &http.Server{Handler: h, ReadHeaderTimeout: 10 * time.Second, IdleTimeout: 2 * time.Minute}
		go func() {
			if err := srv.Serve(l); !errors.Is(err, http.ErrServerClosed) {
				errs <- fmt.Errorf("%s: %w", name, err)
			}
		}()
		return func() { srv.Close() }
	}

	if b := c.BMC; b != nil {
		switch b.Type {
		case BMCRedfish, "": // "" in a configuration from before IPMI
			l, err := listenRedfish(*b)
			if err != nil {
				return err
			}
			defer serve("redfish", l, NewRedfish(m, *b))()
			log.Printf("Redfish on %s", l.Addr())
		case BMCIPMI:
			conn, err := listenIPMI(*b)
			if err != nil {
				return err
			}
			defer conn.Close()
			go func() {
				if err := NewIPMI(m, *b).Serve(conn); err != nil {
					errs <- fmt.Errorf("ipmi: %w", err)
				}
			}()
			log.Printf("IPMI on %s", conn.LocalAddr())
		default:
			return fmt.Errorf("unknown BMC type %q", b.Type)
		}
	}
	// The control socket comes last: it answers once the node is ready.
	os.Remove(c.ControlSocket)
	l, err := net.Listen("unix", c.ControlSocket)
	if err != nil {
		return err
	}
	if err := os.Chmod(c.ControlSocket, 0o600); err != nil {
		return err
	}
	defer serve("control", l, control(m))()

	select {
	case <-ctx.Done():
		log.Print("stopping")
		return nil
	case err := <-errs:
		return err
	}
}

func listenRedfish(b BMCConfig) (net.Listener, error) {
	l, err := net.Listen("tcp", net.JoinHostPort(b.Address, fmt.Sprint(b.Port)))
	if err != nil || b.CertFile == "" {
		return l, err
	}
	load := func(*tls.ClientHelloInfo) (*tls.Certificate, error) {
		cert, err := tls.LoadX509KeyPair(b.CertFile, b.KeyFile)
		return &cert, err
	}
	if _, err := load(nil); err != nil {
		l.Close()
		return nil, fmt.Errorf("BMC certificate: %w", err)
	}
	return tls.NewListener(l, &tls.Config{GetCertificate: load, MinVersion: tls.VersionTLS12}), nil
}

// control is the host's own access to the node, over a root-only socket.
func control(m *Machine) http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /status", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(Status{Power: m.Power()})
	})
	mux.HandleFunc("POST /reset/{type}", func(w http.ResponseWriter, req *http.Request) {
		if err := Reset(m, req.PathValue("type")); err != nil {
			http.Error(w, err.Error(), http.StatusConflict)
		}
	})
	return mux
}

// Client talks to a node's control socket.
type Client struct{ http *http.Client }

func NewClient(socket string) *Client {
	return &Client{&http.Client{
		Timeout: 30 * time.Second,
		Transport: &http.Transport{DisableKeepAlives: true, DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			var d net.Dialer
			return d.DialContext(ctx, "unix", socket)
		}},
	}}
}

func (c *Client) Status(ctx context.Context) (Status, error) {
	var s Status
	body, err := c.do(ctx, http.MethodGet, "/status")
	if err != nil {
		return s, err
	}
	return s, json.Unmarshal(body, &s)
}

// Reset performs a Redfish power action, for nodes without a BMC too.
func (c *Client) Reset(ctx context.Context, typ string) error {
	_, err := c.do(ctx, http.MethodPost, "/reset/"+typ)
	return err
}

func (c *Client) do(ctx context.Context, method, path string) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, method, "http://node"+path, nil)
	if err != nil {
		return nil, err
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode != http.StatusOK {
		return nil, errors.New(strings.TrimSpace(string(body)))
	}
	return body, nil
}
