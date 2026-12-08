package appt

import (
	"fmt"

	"github.com/lianxin255/jumpboard/internal/model"
	"github.com/lianxin255/jumpboard/internal/services"
	"time"
)

// CheckNow probes one mapping at once.
func (a *App) CheckNow(m model.Mapping) error {
	status := services.CheckMapping(m)
	if err := a.Store.SetMappingHealth(m.ID, status, time.Now().UnixMilli()); err != nil {
		return err
	}
	a.setStatus(fmt.Sprintf("「%s」%s", m.Name, healthLabel(status)), status == model.HealthHealthy)
	return nil
}

// healthLabel says a status the way the list does.
func healthLabel(s model.HealthStatus) string {
	switch s {
	case model.HealthHealthy:
		return "健康"
	case model.HealthUnhealthy:
		return "不可达"
	}
	return "未知"
}
