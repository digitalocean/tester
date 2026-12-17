package http

import (
	"context"

	"github.com/digitalocean/tester"
	"github.com/digitalocean/tester/alerting"
	"github.com/digitalocean/tester/slack"
)

// Option is used to inject dependencies into a Server on creation.
type Option func(*options)

type options struct {
	alertManager *alerting.AlertManager
	slackApp     *slack.App
	apiKey       string
	runner       RunEnqueuer
}

// WithAlertManager allows configuring a custom alert manager.
func WithAlertManager(am *alerting.AlertManager) Option {
	return func(opts *options) {
		opts.alertManager = am
	}
}

// WithSlackApp allows configuring a slack app integration.
func WithSlackApp(app *slack.App) Option {
	return func(opts *options) {
		opts.slackApp = app
	}
}

// WithAPIKey allows configuring a symmetric key for api auth.
func WithAPIKey(key string) Option {
	return func(opts *options) {
		opts.apiKey = key
	}
}

// RunEnqueuer enqueues a run of a package. *scheduler.Scheduler implements it.
type RunEnqueuer interface {
	Enqueue(ctx context.Context, packageName string, meta tester.RunMeta, args ...string) (*tester.Run, error)
}

// WithRunEnqueuer enables POST /api/packages/{package_name}/runs, which
// triggers a run on demand.
func WithRunEnqueuer(e RunEnqueuer) Option {
	return func(opts *options) {
		opts.runner = e
	}
}
