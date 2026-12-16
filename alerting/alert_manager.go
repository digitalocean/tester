package alerting

import (
	"context"
	"fmt"

	"github.com/digitalocean/tester"
	"github.com/digitalocean/tester/telemetry"
	"go.opentelemetry.io/otel/metric"
	"golang.org/x/sync/errgroup"
)

type Alert struct {
	Run  *tester.Run
	Test *tester.Test

	BaseURL string
}

type Alerter interface {
	Fire(context.Context, *Alert) error
}

type AlertManager struct {
	baseURL  string
	alerters []Alerter
}

func NewAlertManager(baseURL string, alerters []Alerter) *AlertManager {
	return &AlertManager{
		baseURL:  baseURL,
		alerters: alerters,
	}
}

func (a *AlertManager) RegisterAlerter(alerter Alerter) {
	a.alerters = append(a.alerters, alerter)
}

func (a *AlertManager) Fire(ctx context.Context, alert *Alert) error {
	alert.BaseURL = a.baseURL

	var eg errgroup.Group
	for _, alerter := range a.alerters {
		alerter := alerter
		eg.Go(func() error {
			err := alerter.Fire(ctx, alert)
			// Counted per alerter, because Wait only returns the first
			// error and the caller only logs it.
			result := telemetry.ResultOK
			if err != nil {
				result = telemetry.ResultError
			}
			telemetry.AlertDeliveries.Add(ctx, 1, metric.WithAttributes(
				telemetry.AttrPackage.String(alertPackage(alert)), telemetry.AttrResult.String(result)))
			return err
		})
	}
	err := eg.Wait()
	if err != nil {
		return fmt.Errorf("firing alerts: %w", err)
	}
	return nil
}

func alertPackage(alert *Alert) string {
	switch {
	case alert.Test != nil && alert.Test.Package != "":
		return alert.Test.Package
	case alert.Run != nil:
		return alert.Run.Package
	}
	return ""
}
