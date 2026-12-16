package alerting

import (
	"context"
	"errors"
	"testing"

	"github.com/digitalocean/tester"
	"github.com/digitalocean/tester/telemetry/telemetrytest"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type alerterFunc func(context.Context, *Alert) error

func (f alerterFunc) Fire(ctx context.Context, alert *Alert) error { return f(ctx, alert) }

// A delivery that fails is only logged by the caller, so a broken Slack or
// paging path is invisible unless it is counted.
func TestFire_CountsDeliveriesByResult(t *testing.T) {
	delivered := alerterFunc(func(context.Context, *Alert) error { return nil })
	broken := alerterFunc(func(context.Context, *Alert) error { return errors.New("slack: invalid_auth") })

	am := NewAlertManager("https://e2e.example.com", []Alerter{delivered, broken, broken})
	rec := telemetrytest.Start(t)

	err := am.Fire(context.Background(), &Alert{
		Run:  &tester.Run{Package: "agents"},
		Test: &tester.Test{Package: "agents"},
	})
	require.Error(t, err)

	assert.Equal(t, float64(1), rec.Require("tester.alert.deliveries", map[string]string{"package": "agents", "result": "ok"}).Value)
	assert.Equal(t, float64(2), rec.Require("tester.alert.deliveries", map[string]string{"package": "agents", "result": "error"}).Value)
}

func TestFire_NoAlertersCountsNothing(t *testing.T) {
	am := NewAlertManager("https://e2e.example.com", nil)
	rec := telemetrytest.Start(t)

	require.NoError(t, am.Fire(context.Background(), &Alert{Test: &tester.Test{Package: "agents"}}))
	assert.Empty(t, rec.Points("tester.alert.deliveries"))
}
