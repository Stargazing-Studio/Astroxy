package store

import (
	"bytes"
	"context"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Stargazing-Studio/Astroxy/internal/model"
)

// legacySnapshotBody is a pre-envelope Astroxy backup: the same
// proxies/sources/users collections Backup has always emitted, minus the
// format/version fields R15 added. Every real pre-R15 backup has this shape, so
// Restore must keep accepting it.
const legacySnapshotBody = `{
	"proxies": {"p1": {"ID": "p1", "Host": "1.2.3.4", "Port": 8080}},
	"sources": {"s1": {"id": "s1", "name": "src", "url": "http://example.test/list"}},
	"users":   {"u1": {"id": "u1", "username": "admin", "role": "admin"}}
}`

// TestLegacySnapshotRestores covers the upgrade-compatibility requirement: a
// backup written before the envelope exists must restore into both JSON
// backends instead of failing with "not an Astroxy backup".
func TestLegacySnapshotRestores(t *testing.T) {
	ctx := context.Background()

	sqlSt, err := OpenSQLStore(driverSQLite, sqliteTempDSN(t))
	require.NoError(t, err)
	defer sqlSt.Close()

	for name, st := range map[string]Store{"mem": NewMemStore(), "sqlite": sqlSt} {
		require.NoError(t, st.Restore(ctx, strings.NewReader(legacySnapshotBody)), name)

		nodes, err := st.List(ctx, Filter{})
		require.NoError(t, err, name)
		require.Len(t, nodes, 1, name)
		assert.Equal(t, "p1", nodes[0].ID, name)

		sources, err := st.ListSources(ctx)
		require.NoError(t, err, name)
		require.Len(t, sources, 1, name)
		assert.Equal(t, "s1", sources[0].ID, name)

		users, err := st.ListUsers(ctx)
		require.NoError(t, err, name)
		require.Len(t, users, 1, name)
		assert.Equal(t, "admin", users[0].Username, name)
	}
}

// TestLegacyEmptySnapshotRestores: a legacy backup taken from an empty store
// carries the three collections as empty objects. It is still a genuine backup
// (and still clears the store), so it must be accepted.
func TestLegacyEmptySnapshotRestores(t *testing.T) {
	ctx := context.Background()
	st := NewMemStore()
	require.NoError(t, st.Save(ctx, model.Proxy{ID: "pre-existing"}))

	require.NoError(t, st.Restore(ctx, strings.NewReader(`{"proxies":{},"sources":{},"users":{}}`)))

	nodes, err := st.List(ctx, Filter{})
	require.NoError(t, err)
	assert.Empty(t, nodes, "legacy empty backup must clear the store")
}

// TestLegacySnapshotMalformedStillRejected keeps the legacy door narrow: a
// structurally legacy-shaped document is only accepted when its records are
// consistent. A key/record ID mismatch, a missing collection, or a collection
// of the wrong JSON type all stay rejected, leaving live data untouched.
func TestLegacySnapshotMalformedStillRejected(t *testing.T) {
	ctx := context.Background()

	for name, body := range map[string]string{
		"key/record mismatch":    `{"proxies":{"wrong":{"ID":"other"}},"sources":{},"users":{}}`,
		"empty key":              `{"proxies":{"":{"ID":""}},"sources":{},"users":{}}`,
		"source id mismatch":     `{"proxies":{},"sources":{"s1":{"id":"s2"}},"users":{}}`,
		"user id mismatch":       `{"proxies":{},"sources":{},"users":{"u1":{"id":"u2"}}}`,
		"missing collection":     `{"proxies":{},"sources":{}}`,
		"null collection":        `{"proxies":null,"sources":{},"users":{}}`,
		"collection wrong type":  `{"proxies":[1,2,3],"sources":{},"users":{}}`,
		"unrelated json":         `{"description":"not an Astroxy backup"}`,
		"bare object":            `{}`,
		"version without format": `{"version":1,"proxies":{},"sources":{},"users":{}}`,
	} {
		st := NewMemStore()
		require.NoError(t, st.Save(ctx, model.Proxy{ID: "pre-existing"}))
		err := st.Restore(ctx, strings.NewReader(body))
		assert.Error(t, err, "%s must be rejected", name)

		nodes, lerr := st.List(ctx, Filter{})
		require.NoError(t, lerr)
		assert.Len(t, nodes, 1, "%s: rejected snapshot must not clear existing data", name)
	}
}

// TestEnvelopeStillRoundTrips confirms the R15 path is unchanged: what Backup
// writes (envelope) still restores, and both JSON backends interoperate so a
// snapshot is portable between the mem and SQL stores.
func TestEnvelopeStillRoundTrips(t *testing.T) {
	ctx := context.Background()

	mem := NewMemStore()
	require.NoError(t, mem.Save(ctx, model.Proxy{ID: "portable"}))
	var fromMem bytes.Buffer
	require.NoError(t, mem.Backup(ctx, &fromMem))

	sqlSt, err := OpenSQLStore(driverSQLite, sqliteTempDSN(t))
	require.NoError(t, err)
	defer sqlSt.Close()
	require.NoError(t, sqlSt.Restore(ctx, bytes.NewReader(fromMem.Bytes())), "mem snapshot must restore into sql")

	nodes, err := sqlSt.List(ctx, Filter{})
	require.NoError(t, err)
	require.Len(t, nodes, 1)
	assert.Equal(t, "portable", nodes[0].ID)

	// sql → mem, the other direction.
	var fromSQL bytes.Buffer
	require.NoError(t, sqlSt.Backup(ctx, &fromSQL))
	dst := NewMemStore()
	require.NoError(t, dst.Restore(ctx, bytes.NewReader(fromSQL.Bytes())), "sql snapshot must restore into mem")
	nodes, err = dst.List(ctx, Filter{})
	require.NoError(t, err)
	require.Len(t, nodes, 1)
	assert.Equal(t, "portable", nodes[0].ID)
}

// TestEmptyStoreJSONBackupRestores guards the empty-store round trip for the
// JSON backends: Backup always emits the three collections (as {}), so its own
// output must never be rejected by the required-collection check.
func TestEmptyStoreJSONBackupRestores(t *testing.T) {
	ctx := context.Background()

	for name, newSt := range map[string]func() Store{
		"mem": NewMemStore,
		"sqlite": func() Store {
			st, err := OpenSQLStore(driverSQLite, sqliteTempDSN(t))
			require.NoError(t, err)
			return st
		},
	} {
		src := newSt()
		defer src.Close()
		var buf bytes.Buffer
		require.NoError(t, src.Backup(ctx, &buf), name)

		dst := newSt()
		defer dst.Close()
		require.NoError(t, dst.Restore(ctx, bytes.NewReader(buf.Bytes())), name, "empty backup must round-trip")

		nodes, err := dst.List(ctx, Filter{})
		require.NoError(t, err, name)
		assert.Empty(t, nodes, name)
	}
}
