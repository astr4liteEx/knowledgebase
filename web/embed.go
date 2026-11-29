// Package web carries the embedded admin UI templates and static assets.
// The UI loads no external resources: the stylesheet, htmx and every font are
// served by the binary (ADR 0005).
package web

import "embed"

// Files holds the templates and static assets.
//
//go:embed templates/*.html static/*
var Files embed.FS
