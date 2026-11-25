package app

import (
	"net/http"
	"time"
)

func (a *App) handleRefreshUsageSnapshots(w http.ResponseWriter, r *http.Request) error {
	if err := requireMethod(r, http.MethodPost); err != nil {
		return err
	}
	if _, err := a.adminUser(r.Context(), r); err != nil {
		return err
	}
	result, err := a.refreshUsageSnapshots(r.Context(), time.Now())
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, result)
	return nil
}
