package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"
)

// Company is a company a user may optionally belong to. Creating one is
// Superadmin-only (enforced at the route layer, not here); membership on a
// User is nullable and stays that way for every user, now and in the future.
type Company struct {
	ID        string
	Name      string
	CreatedAt time.Time
}

const companyCols = `id, name, created_at`

func scanCompany(row interface{ Scan(...any) error }) (*Company, error) {
	var c Company
	if err := row.Scan(&c.ID, &c.Name, &c.CreatedAt); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, ErrNotFound
		}
		return nil, err
	}
	return &c, nil
}

// CreateCompany creates a new company. A plain, ungated store primitive -
// the route layer (Superadmin-only) decides who may call it.
func (s *Store) CreateCompany(ctx context.Context, name string) (*Company, error) {
	c := &Company{ID: newID("co_"), Name: name, CreatedAt: s.now()}
	_, err := s.db.ExecContext(ctx,
		`INSERT INTO companies (id, name, created_at) VALUES (?, ?, ?)`,
		c.ID, c.Name, c.CreatedAt)
	if err != nil {
		return nil, fmt.Errorf("create company: %w", err)
	}
	return c, nil
}

// CompanyByID looks up a company by id. ErrNotFound if there is no such
// company.
func (s *Store) CompanyByID(ctx context.Context, id string) (*Company, error) {
	return scanCompany(s.db.QueryRowContext(ctx, `SELECT `+companyCols+` FROM companies WHERE id = ?`, id))
}

// ListCompanies returns every company, newest first.
func (s *Store) ListCompanies(ctx context.Context) ([]Company, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT `+companyCols+` FROM companies ORDER BY created_at DESC, id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Company
	for rows.Next() {
		c, err := scanCompany(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *c)
	}
	return out, rows.Err()
}
