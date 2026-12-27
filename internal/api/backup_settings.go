package api

import (
	"context"
	"errors"
	"log"
	"mime"
	"net/http"
	"time"

	"github.com/Cnkore007/Linyan/internal/keychain"
	"github.com/Cnkore007/Linyan/internal/legacy"
)

func (s *Server) registerBackupRoutes() {
	s.mux.HandleFunc("GET /api/legacy/backup/settings", s.handleBackupSettings)
	s.mux.HandleFunc("PUT /api/legacy/backup/settings", s.handleUpdateBackupSettings)
	s.mux.HandleFunc("GET /api/legacy/attachments", s.handleListLegacyAttachments)
	s.mux.HandleFunc("POST /api/legacy/attachments", s.handleAddLegacyAttachment)
	s.mux.HandleFunc("POST /api/legacy/attachments/{id}/save", s.handleSaveLegacyAttachment)
}

func (s *Server) backupManager() *legacy.BackupManager {
	return legacy.NewBackupManager(s.store, s.dataDir, keychain.New("com.cnkore.linyan.backup"))
}

// StartBackupScheduler starts the single recurring-backup worker for this server.
func (s *Server) StartBackupScheduler(ctx context.Context) {
	s.backupSchedulerOnce.Do(func() {
		manager := s.backupManager()
		go func() {
			ticker := time.NewTicker(15 * time.Second)
			defer ticker.Stop()
			for {
				if err := manager.RunDue(ctx, time.Now()); err != nil && ctx.Err() == nil {
					log.Printf("linyan-daemon: scheduled backup: %v", err)
				}
				select {
				case <-ctx.Done():
					return
				case <-ticker.C:
				}
			}
		}()
	})
}

func (s *Server) handleBackupSettings(w http.ResponseWriter, r *http.Request) {
	if !requireHostLocalRequest(w, r) {
		return
	}
	status, err := s.backupManager().Status(r.Context())
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, status)
}

func (s *Server) handleUpdateBackupSettings(w http.ResponseWriter, r *http.Request) {
	if !requireHostLocalRequest(w, r) || !requireLegacyJSON(w, r) {
		return
	}
	var input struct {
		legacy.BackupConfig
		Passphrase *string `json:"passphrase"`
	}
	r.Body = http.MaxBytesReader(w, r.Body, 16*1024)
	if err := readJSON(r, &input); err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	status, err := s.backupManager().Update(r.Context(), input.BackupConfig, input.Passphrase, time.Now())
	if err != nil {
		code := http.StatusBadRequest
		if errors.Is(err, legacy.ErrBackupBusy) {
			code = http.StatusConflict
		}
		writeErr(w, code, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, status)
}

func (s *Server) handleListLegacyAttachments(w http.ResponseWriter, r *http.Request) {
	if !requireHostLocalRequest(w, r) {
		return
	}
	attachments, err := s.store.ListLegacyAttachments(r.Context())
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, attachments)
}

func (s *Server) handleAddLegacyAttachment(w http.ResponseWriter, r *http.Request) {
	if !requireHostLocalRequest(w, r) || !requireLegacyJSON(w, r) {
		return
	}
	var input struct {
		Path string `json:"path"`
	}
	r.Body = http.MaxBytesReader(w, r.Body, 16*1024)
	if err := readJSON(r, &input); err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	attachment, err := legacy.AddAttachment(r.Context(), s.store, input.Path)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusCreated, attachment)
}

func (s *Server) handleSaveLegacyAttachment(w http.ResponseWriter, r *http.Request) {
	if !requireHostLocalRequest(w, r) || !requireLegacyJSON(w, r) {
		return
	}
	var input struct {
		Directory string `json:"directory"`
	}
	r.Body = http.MaxBytesReader(w, r.Body, 16*1024)
	if err := readJSON(r, &input); err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	path, err := legacy.SaveAttachment(r.Context(), s.store, r.PathValue("id"), input.Directory)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"path": path})
}

func requireLegacyJSON(w http.ResponseWriter, r *http.Request) bool {
	mediaType, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if err != nil || mediaType != "application/json" {
		writeErr(w, http.StatusUnsupportedMediaType, "expected application/json")
		return false
	}
	return true
}
