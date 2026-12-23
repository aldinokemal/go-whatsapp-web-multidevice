package doctor

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"testing"
	"time"

	"github.com/aldinokemal/go-whatsapp-web-multidevice/pkg/pgtest"
	"github.com/stretchr/testify/require"
)

func TestDoctorPostgresOptIn(t *testing.T) {
	calls := 0
	ping := func(ctx context.Context, dsn string) error {
		calls++
		deadline, ok := ctx.Deadline()
		require.True(t, ok)
		require.LessOrEqual(t, time.Until(deadline), 5*time.Second)
		require.Contains(t, dsn, "sslmode=verify-full")
		if calls == 2 {
			return errors.New("denied CANARY")
		}
		return nil
	}
	stores := []Store{
		{"session", "postgres://user:CANARY@db/test"},
		{"keys", "postgres://user:CANARY@db/test?sslmode=verify-full"},
		{"chat", "postgres://db/other"},
		{"oauth", "file:test.db"},
	}
	bad := append(stores, Store{"extra", "postgres://db:bad/test"})
	require.Equal(t, "POSTGRES_UNREACHABLE", checkPostgres(t.Context(), bad, ping)[0].Code)
	require.Zero(t, calls)
	checks := checkPostgres(t.Context(), stores, ping)
	require.Equal(t, 2, calls)
	require.Equal(t, "POSTGRES_REACHABLE", checks[0].Code)
	require.Equal(t, "POSTGRES_UNREACHABLE", checks[1].Code)
	require.NotContains(t, fmt.Sprint(checks), "CANARY")
	require.Equal(t, "POSTGRES_NOT_CONFIGURED", CheckPostgres(t.Context(), nil)[0].Code)
}

func TestDoctorPostgresHandshakeTimeout(t *testing.T) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	defer l.Close()
	start := time.Now()
	ctx, cancel := context.WithTimeout(t.Context(), 150*time.Millisecond)
	defer cancel()
	checks := CheckPostgres(ctx, []Store{{"session", "postgres://" + l.Addr().String() + "/db?connect_timeout=2"}})
	require.Equal(t, "POSTGRES_UNREACHABLE", checks[0].Code)
	require.ErrorIs(t, ctx.Err(), context.DeadlineExceeded)
	require.Less(t, time.Since(start), time.Second)
}

func TestDoctorPostgresFixture(t *testing.T) {
	db, uri := pgtest.Open(t)
	checks := CheckPostgres(t.Context(), []Store{{"session", uri}})
	require.Equal(t, "POSTGRES_REACHABLE", checks[0].Code)
	var tables int
	require.NoError(t, db.QueryRow("SELECT count(*) FROM pg_tables WHERE schemaname=current_schema()").Scan(&tables))
	require.Zero(t, tables)
}

func TestDoctorPostgresTLSRefusal(t *testing.T) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	defer listener.Close()
	done := make(chan int, 1)
	go func() {
		attempts := 0
		for {
			conn, err := listener.Accept()
			if err != nil {
				done <- attempts
				return
			}
			attempts++
			// PostgreSQL SSLRequest. Reject TLS and detect any plaintext retry.
			var request [8]byte
			if _, err := io.ReadFull(conn, request[:]); err != nil || request != [8]byte{0, 0, 0, 8, 4, 210, 22, 47} {
				t.Error("expected only an SSLRequest")
			}
			if _, err := conn.Write([]byte("N")); err != nil {
				t.Error(err)
			}
			if err := conn.SetReadDeadline(time.Now().Add(time.Second)); err != nil {
				t.Error(err)
			} else if n, err := conn.Read(request[:]); n != 0 || !errors.Is(err, io.EOF) {
				t.Errorf("expected close after TLS refusal, got %d bytes and %v", n, err)
			}
			conn.Close()
		}
	}()
	checks := CheckPostgres(t.Context(), []Store{{"session", "postgres://test@" + listener.Addr().String() + "/db?sslmode=prefer"}})
	listener.Close()
	require.Equal(t, 1, <-done)
	require.Equal(t, "POSTGRES_UNREACHABLE", checks[0].Code)
}
