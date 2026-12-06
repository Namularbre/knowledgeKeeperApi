package sql

import "embed"

//go:embed *.sql
var Schema embed.FS
