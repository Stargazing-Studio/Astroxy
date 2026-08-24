package api

import (
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"time"
)

// backupBodyLimit caps the size of an uploaded restore image. A bbolt snapshot
// of a proxy pool is modest (tens of MB even for very large pools), but the
// restore endpoint accepts an arbitrary file upload, so we cap it well above
// any realistic snapshot while preventing an unbounded upload from exhausting
// memory or disk. 256 MiB is deliberately generous: a restore from a
// pathological or future-size database still succeeds, and the temp-file path
// in store.Restore spills to disk rather than holding it all in RAM.
const backupBodyLimit = 256 << 20 // 256 MiB

// handleBackup streams a complete, self-contained database snapshot to the
// client. It calls Store.Backup, which for bbolt is Tx.WriteTo — a valid
// bbolt file image the operator can later restore via POST /api/restore or
// inspect/offline with bbolt tooling. The download is admin-only
// (rbacAllowed gates /api/backup) and audited via sensitiveReadPrefixes, so
// every snapshot exfiltration is recorded.
//
// A copy is also written to the configured backup_dir (when set) so an
// operator who downloads but loses the file still has an on-disk safety copy;
// the on-disk write is best-effort and never blocks the download stream.
func (s *Server) handleBackup(w http.ResponseWriter, r *http.Request) {
	ts := s.nowT().Format("20060102-150405")
	filename := "astroxy-" + ts + ".db"

	w.Header().Set("Content-Type", "application/octet-stream")
	w.Header().Set("Content-Disposition", `attachment; filename="`+filename+`"`)

	// Tee the stream to the on-disk backup dir when configured. The file is
	// written best-effort: a write failure is logged but never breaks the
	// download the operator asked for.
	var sink io.Writer = w
	var closers []io.Closer
	s.cfgMu.RLock()
	backupDir := s.cfg.Store.BackupDir
	s.cfgMu.RUnlock()
	if backupDir != "" {
		if f, err := openBackupFile(backupDir, filename); err == nil {
			sink = io.MultiWriter(w, f)
			closers = append(closers, f)
		} else {
			// Best-effort: fall through to streaming-only. Logged so an
			// operator notices a misconfigured backup_dir.
			if s.logs != nil {
				s.logs.AppendWith("warn", "backup: could not write on-disk copy to "+filepath.Join(backupDir, filename)+": "+err.Error(), actorFromContext(r.Context()), ipFromContext(r.Context(), r), s.nowT())
			}
		}
	}
	defer func() {
		for _, c := range closers {
			_ = c.Close()
		}
	}()

	if err := s.store.Backup(r.Context(), sink); err != nil {
		// We may have already written part of the response body (headers +
		// partial stream), so we cannot switch to a JSON error here. Log and
		// abort; the client observes a truncated download.
		if s.logs != nil {
			s.logs.AppendWith("error", "backup: stream failed: "+err.Error(), actorFromContext(r.Context()), ipFromContext(r.Context(), r), s.nowT())
		}
		return
	}
}

// openBackupFile creates backupDir (if needed) and opens filename inside it for
// writing. It is a helper so handleBackup's happy path stays readable.
func openBackupFile(dir, filename string) (*os.File, error) {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, err
	}
	return os.OpenFile(filepath.Join(dir, filename), os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
}

// handleRestore replaces the live store contents from an uploaded snapshot.
// It reads the body (capped at backupBodyLimit), writes a pre-restore safety
// copy of the live database to backup_dir (best-effort), then calls
// Store.Restore. Restore rebuilds the live database in place — it does NOT
// close/reopen the shared *bbolt.DB handle — so the API server, token store,
// and audit buffer keep working against the restored data.
//
// Restore is always reload-required in the response: the live store is rebuilt,
// but long-lived in-memory state outside the store (the scheduler's fetched
// node set, the entry listener's key set, caches) is not invalidated by a
// store-level restore, so the operator should restart to guarantee every
// subsystem observes the restored data. Admin-only (rbacAllowed gates
// /api/restore).
func (s *Server) handleRestore(w http.ResponseWriter, r *http.Request) {
	// Pre-restore safety copy: snapshot the live DB to disk before we touch it
	// so a bad restore can be rolled back by hand. Best-effort — a failure here
	// does not block the restore, but is logged loudly.
	s.cfgMu.RLock()
	backupDir := s.cfg.Store.BackupDir
	s.cfgMu.RUnlock()
	if backupDir != "" {
		ts := s.nowT().Format("20060102-150405")
		name := "pre-restore-" + ts + ".db"
		path := filepath.Join(backupDir, name)
		if f, err := openBackupFile(backupDir, name); err == nil {
			if berr := s.store.Backup(r.Context(), f); berr != nil && s.logs != nil {
				s.logs.AppendWith("warn", "restore: pre-restore safety copy failed: "+berr.Error(), actorFromContext(r.Context()), ipFromContext(r.Context(), r), s.nowT())
			}
			_ = f.Close()
		} else if s.logs != nil {
			s.logs.AppendWith("warn", "restore: could not open pre-restore safety copy at "+path+": "+err.Error(), actorFromContext(r.Context()), ipFromContext(r.Context(), r), s.nowT())
		}
	}

	// Read the uploaded image, capped at backupBodyLimit.
	limited := io.LimitReader(r.Body, backupBodyLimit+1)
	if err := s.store.Restore(r.Context(), limited); err != nil {
		writeError(w, http.StatusBadRequest, fmt.Errorf("restore failed: %w", err))
		return
	}

	// Restore replaced the persisted sessions bucket, but the Authenticator's
	// in-memory fast-path map still holds tokens issued against the pre-restore
	// store. Drop them so every live session must re-validate against the
	// restored persisted store on its next request — a compromised session that
	// exists only in memory (not in the restored snapshot) is revoked here
	// without a process restart. We deliberately do NOT call DeleteAllSessions:
	// Restore has already populated the persisted store with the snapshot's
	// legitimate sessions, and wiping them would revoke users who are still
	// valid in the restored state.
	if s.auth != nil {
		s.auth.InvalidateAllTokens()
	}

	// Audit a successful restore: it rewrites the entire store, so it is one
	// of the most consequential mutations an operator can make.
	if s.logs != nil {
		s.logs.AppendWith("audit", "POST /api/restore -> store rebuilt from uploaded snapshot", actorFromContext(r.Context()), ipFromContext(r.Context(), r), s.nowT())
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"ok":             true,
		"reloadRequired": true,
		"restoredAt":     s.nowT().UTC().Format(time.RFC3339),
	})
}
