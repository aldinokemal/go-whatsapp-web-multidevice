package doctor

import (
	"context"
	"database/sql"
	"errors"
	"net"
	"os"
	"sync/atomic"
	"time"

	"github.com/aldinokemal/go-whatsapp-web-multidevice/infrastructure/whatsapp"
	"github.com/aldinokemal/go-whatsapp-web-multidevice/internal/cli"
	"github.com/lib/pq"
)

// Store is internal probe input. URIs may contain credentials.
type Store struct{ Role, URI string }

func CheckPostgres(ctx context.Context, stores []Store) []cli.Check {
	return checkPostgres(ctx, stores, pingPostgres)
}

func checkPostgres(ctx context.Context, stores []Store, ping func(context.Context, string) error) []cli.Check {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	var targets []Store
	seen := make(map[string]bool)
	for _, store := range stores {
		if !whatsapp.IsPostgresURI(store.URI) {
			continue
		}
		dsn, err := whatsapp.PostgresDSN(store.URI)
		if err != nil {
			return []cli.Check{{ID: "postgres." + store.Role, Status: "fail", Code: "POSTGRES_UNREACHABLE"}}
		}
		if !seen[dsn] {
			targets = append(targets, Store{store.Role, dsn})
			seen[dsn] = true
		}
	}
	if len(targets) == 0 {
		return []cli.Check{{ID: "postgres", Status: "fail", Code: "POSTGRES_NOT_CONFIGURED"}}
	}
	// lib/pq prints the connection settings to stderr before dialing.
	if os.Getenv("PQGO_DEBUG") == "1" {
		return []cli.Check{{ID: "postgres", Status: "fail", Code: "POSTGRES_TRACE_ENABLED"}}
	}
	var checks []cli.Check
	for _, target := range targets {
		c := cli.Check{ID: "postgres." + target.Role, Status: "pass", Code: "POSTGRES_REACHABLE"}
		if ctx.Err() != nil || ping(ctx, target.URI) != nil {
			c.Status, c.Code = "fail", "POSTGRES_UNREACHABLE"
		}
		checks = append(checks, c)
	}
	return checks
}

func pingPostgres(ctx context.Context, dsn string) error {
	cfg, err := pq.NewConfig(dsn)
	if err != nil {
		return err
	}
	// Doctor makes one connectivity attempt. lib/pq v1.12.3 otherwise
	// restarts its prefer-standby fallback indefinitely on failure.
	if cfg.TargetSessionAttrs == pq.TargetSessionAttrsPreferStandby {
		cfg.TargetSessionAttrs = pq.TargetSessionAttrsAny
	}
	connector, err := pq.NewConnectorConfig(cfg)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	connector.Dialer(&probeDialer{probe: ctx})
	db := sql.OpenDB(connector)
	defer db.Close()
	db.SetMaxOpenConns(1)
	return db.PingContext(ctx)
}

// Bound the handshake as well as the TCP dial. Reject driver retries,
// including lib/pq's plaintext fallback for sslmode=prefer.
type probeDialer struct {
	net.Dialer
	probe context.Context
	used  atomic.Bool
}

func (d *probeDialer) DialContext(ctx context.Context, network, address string) (net.Conn, error) {
	if !d.used.CompareAndSwap(false, true) {
		return nil, errors.New("probe connection already attempted")
	}
	conn, err := d.Dialer.DialContext(ctx, network, address)
	if err == nil {
		context.AfterFunc(d.probe, func() { _ = conn.Close() })
	}
	return conn, err
}

func (d *probeDialer) DialTimeout(network, address string, timeout time.Duration) (net.Conn, error) {
	ctx, cancel := context.WithTimeout(d.probe, timeout)
	defer cancel()
	return d.DialContext(ctx, network, address)
}
