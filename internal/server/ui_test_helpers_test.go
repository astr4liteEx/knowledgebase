package server

import (
	"context"

	"github.com/astr4liteEx/knowledgebase/internal/check"
	"github.com/astr4liteEx/knowledgebase/internal/store"
)

func saveSet(ctx context.Context, ts *testServer, name, checkName string) error {
	return check.SaveSet(ctx, ts.store, check.Set{Name: name, Stages: [][]string{{checkName}}}, store.Actor{ID: "test", Name: "test"})
}
