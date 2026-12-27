// Package query provides read models for one authenticated workspace.
package query

import "database/sql"

type Service struct{ db *sql.DB }

func New(db *sql.DB) Service { return Service{db: db} }
