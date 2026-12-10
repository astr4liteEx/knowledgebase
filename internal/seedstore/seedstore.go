// Package seedstore applies the embedded built-in types, keys, checks and
// check sets to a store. It sits above internal/store and internal/seed so
// store tests can import seed without an import cycle.
package seedstore

import (
	"context"
	"errors"
	"slices"

	"github.com/astr4liteEx/knowledgebase/internal/check"
	"github.com/astr4liteEx/knowledgebase/internal/store"
	"github.com/astr4liteEx/knowledgebase/seed"
)

// Ensure seeds missing built-ins. Existing records are left alone.
func Ensure(ctx context.Context, st *store.Store, actor store.Actor) error {
	keys, err := seed.Keys()
	if err != nil {
		return err
	}
	for _, key := range keys {
		if _, err := st.Key(ctx, key.Name); err == nil {
			continue
		} else if !errors.Is(err, store.ErrNotFound) {
			return err
		}
		if _, err := st.PutKey(ctx, key, "", actor); err != nil {
			return err
		}
	}
	types, err := seed.Types()
	if err != nil {
		return err
	}
	for _, typ := range types {
		if _, err := st.Type(ctx, typ.Name); err == nil {
			continue
		} else if !errors.Is(err, store.ErrNotFound) {
			return err
		}
		if _, err := st.PutType(ctx, typ, "", actor); err != nil {
			return err
		}
	}
	data, err := seed.CheckSeedYAML()
	if err != nil {
		return err
	}
	definitions, sets, err := check.ParseSeed(data)
	if err != nil {
		return err
	}
	for _, definition := range definitions {
		if _, err := st.Check(ctx, definition.Name); err == nil {
			continue
		} else if !errors.Is(err, store.ErrNotFound) {
			return err
		}
		if err := check.SaveDefinition(ctx, st, definition, actor); err != nil {
			return err
		}
	}
	for _, set := range sets {
		if _, err := st.CheckSet(ctx, set.Name); err == nil {
			continue
		} else if !errors.Is(err, store.ErrNotFound) {
			return err
		}
		if err := check.SaveSet(ctx, st, set, actor); err != nil {
			return err
		}
	}
	aliases, err := seed.LifecycleAliases()
	if err != nil {
		return err
	}
	current, err := st.LifecycleAliases(ctx)
	if err != nil {
		return err
	}
	if !slices.Equal(current, aliases) {
		if err := st.ReplaceLifecycleAliases(ctx, aliases); err != nil {
			return err
		}
	}
	return nil
}
