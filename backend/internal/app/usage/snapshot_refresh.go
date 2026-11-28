package usage

import (
	"cpa-pool/backend/internal/app/core"
	"net/http"
	"time"
)

func (s *Service) handleRefreshUsageSnapshots(w http.ResponseWriter, r *http.Request) error {
	if err := core.RequireMethod(r, http.MethodPost); err != nil {
		return err
	}
	if _, err := s.rt.AdminUser(r.Context(), r); err != nil {
		return err
	}
	result, err := s.refreshUsageSnapshots(r.Context(), time.Now())
	if err != nil {
		return err
	}
	core.WriteJSON(w, http.StatusOK, result)
	return nil
}
