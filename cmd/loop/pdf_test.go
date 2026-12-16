package main

import (
	"bytes"
	"context"
	"errors"
	"io"
	"log/slog"
	"sync/atomic"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/radutopala/loop/internal/api"
	"github.com/radutopala/loop/internal/pdfrender"
)

// fakePDF is a pdfService that renders nothing and records its lifecycle.
type fakePDF struct {
	monitoring atomic.Bool
	stopped    atomic.Bool
}

func (*fakePDF) Render(context.Context, string, string, io.Writer) error { return nil }

func (f *fakePDF) RunIdleMonitor(ctx context.Context, interval, idle time.Duration) {
	if interval == time.Minute && idle == pdfrender.IdleTimeout {
		f.monitoring.Store(true)
	}
	<-ctx.Done()
}

func (f *fakePDF) Stop(context.Context) { f.stopped.Store(true) }

type noGate struct{}

func (noGate) WaitBuilds(context.Context, []string, func(string)) error { return nil }

func (s *MainSuite) TestStartPDFRenderer() {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	fake := &fakePDF{}
	var gotImage string
	s.app.newPDFRenderer = func(image string, _ pdfrender.ImageGate, _ *slog.Logger) (pdfService, error) {
		gotImage = image
		return fake, nil
	}
	srv := api.NewServer(nil, nil, nil, nil, nil, slog.Default())
	pdf := s.app.startPDFRenderer(ctx, srv, "loop-chrome:latest", noGate{}, slog.Default())
	require.Same(s.T(), fake, pdf)
	require.Equal(s.T(), "loop-chrome:latest", gotImage)
	require.Eventually(s.T(), fake.monitoring.Load, 5*time.Second, time.Millisecond)
}

func (s *MainSuite) TestStartPDFRendererUnavailable() {
	var logs bytes.Buffer
	s.app.newPDFRenderer = func(string, pdfrender.ImageGate, *slog.Logger) (pdfService, error) {
		return nil, errors.New("no docker")
	}
	srv := api.NewServer(nil, nil, nil, nil, nil, slog.Default())
	pdf := s.app.startPDFRenderer(context.Background(), srv, "img", noGate{}, slog.New(slog.NewTextHandler(&logs, nil)))
	require.Nil(s.T(), pdf)
	require.Contains(s.T(), logs.String(), "PDF export unavailable")
}

func (s *MainSuite) TestDefaultNewPDFRenderer() {
	pdf, err := newApp().newPDFRenderer("loop-chrome:latest", noGate{}, slog.Default())
	require.NoError(s.T(), err)
	require.IsType(s.T(), &pdfrender.Renderer{}, pdf)
}

func (s *MainSuite) TestDefaultNewPDFRendererDockerError() {
	s.T().Setenv("DOCKER_TLS_VERIFY", "1")
	s.T().Setenv("DOCKER_CERT_PATH", "/nonexistent/certs")
	_, err := newApp().newPDFRenderer("loop-chrome:latest", noGate{}, slog.Default())
	require.Error(s.T(), err)
}
