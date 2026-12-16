package pdfrender

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"sync"
	"time"

	containertypes "github.com/docker/docker/api/types/container"
	"github.com/docker/docker/api/types/network"
	"github.com/docker/go-connections/nat"
	ocispec "github.com/opencontainers/image-spec/specs-go/v1"
)

const (
	// containerName is the sidecar's, one per daemon.
	containerName = "loop-pdf"
	// cdpPort is the port the image's Chrome takes CDP on.
	cdpPort nat.Port = "9222/tcp"
	// memoryLimit caps the sidecar: a page is printed at a time per export.
	memoryLimit = 1 << 30
	// IdleTimeout is how long the sidecar outlives its last export.
	IdleTimeout = 5 * time.Minute
)

// chromeArgs are appended to the image's own Chrome flags. Every request the
// page makes goes to a proxy that isn't there, loopback included: what's
// printed is the HTML sent, and nothing it names is fetched.
var chromeArgs = []string{
	"--disable-extensions",
	"--proxy-server=http://127.0.0.1:9",
	"--proxy-bypass-list=<-loopback>",
	"about:blank",
}

// DockerClient is the part of the Docker API the renderer uses.
type DockerClient interface {
	ContainerCreate(ctx context.Context, config *containertypes.Config, hostConfig *containertypes.HostConfig, networkingConfig *network.NetworkingConfig, platform *ocispec.Platform, containerName string) (containertypes.CreateResponse, error)
	ContainerStart(ctx context.Context, container string, options containertypes.StartOptions) error
	ContainerRemove(ctx context.Context, container string, options containertypes.RemoveOptions) error
	ContainerInspect(ctx context.Context, containerID string) (containertypes.InspectResponse, error)
}

// ImageGate holds a start back while its image is being built.
type ImageGate interface {
	WaitBuilds(ctx context.Context, images []string, onWait func(image string)) error
}

// Renderer prints HTML to PDF in its own headless Chrome sidecar, started on
// the first export and removed once idle.
type Renderer struct {
	api    DockerClient
	image  string
	gate   ImageGate
	logger *slog.Logger
	chrome chrome
	// inContainer is set when the daemon runs in a container itself: the
	// sidecar's published port is then on the Docker host, out of reach, so
	// it's reached on its bridge address.
	inContainer bool
	ready       func(ctx context.Context, addr string) bool
	startupWait time.Duration
	pollDelay   time.Duration
	now         func() time.Time

	mu          sync.Mutex
	containerID string
	addr        string
	active      int
	lastUsed    time.Time
}

// New returns a renderer that runs Chrome from image once asked to print.
func New(api DockerClient, image string, gate ImageGate, logger *slog.Logger) *Renderer {
	_, err := os.Stat("/.dockerenv")
	return &Renderer{
		api:         api,
		image:       image,
		gate:        gate,
		logger:      logger,
		chrome:      defaultChrome(),
		inContainer: err == nil,
		ready:       cdpReady,
		startupWait: 30 * time.Second,
		pollDelay:   250 * time.Millisecond,
		now:         time.Now,
	}
}

// Render writes body, titled title, to w as a PDF. Nothing is written when
// it fails before Chrome starts handing the PDF over.
func (r *Renderer) Render(ctx context.Context, title, body string, w io.Writer) error {
	addr, err := r.acquire(ctx)
	if err != nil {
		return err
	}
	defer r.release()
	return r.chrome.print(ctx, "ws://"+addr, Document(title, body), w)
}

// RunIdleMonitor removes the sidecar once no export has used it for idle,
// checking every interval until ctx ends.
func (r *Renderer) RunIdleMonitor(ctx context.Context, interval, idle time.Duration) {
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			r.stopIdle(ctx, idle)
		}
	}
}

// Stop removes the sidecar, if one runs.
func (r *Renderer) Stop(ctx context.Context) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.containerID != "" {
		r.remove(ctx, r.containerID)
	}
}

func (r *Renderer) stopIdle(ctx context.Context, idle time.Duration) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.containerID == "" || r.active > 0 || r.now().Sub(r.lastUsed) < idle {
		return
	}
	r.logger.Info("removing the idle PDF renderer", "container_id", r.containerID)
	r.remove(ctx, r.containerID)
}

// acquire returns the sidecar's CDP address, starting one if none runs, and
// counts an export in progress until release.
func (r *Renderer) acquire(ctx context.Context) (string, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.containerID == "" || !r.running(ctx, r.containerID) {
		if err := r.start(ctx); err != nil {
			return "", err
		}
	}
	r.active++
	return r.addr, nil
}

func (r *Renderer) release() {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.active--
	r.lastUsed = r.now()
}

func (r *Renderer) running(ctx context.Context, id string) bool {
	info, err := r.api.ContainerInspect(ctx, id)
	return err == nil && info.ContainerJSONBase != nil && info.State != nil && info.State.Running
}

// start creates the sidecar; r.mu is held.
func (r *Renderer) start(ctx context.Context) error {
	r.containerID, r.addr = "", ""
	// One by this name is left by an earlier daemon, or is ours and died.
	_ = r.api.ContainerRemove(ctx, containerName, containertypes.RemoveOptions{Force: true})
	err := r.gate.WaitBuilds(ctx, []string{r.image}, func(image string) {
		r.logger.Info("waiting for the image build before starting the PDF renderer", "image", image)
	})
	if err != nil {
		return fmt.Errorf("waiting for the image build: %w", err)
	}
	resp, err := r.api.ContainerCreate(ctx,
		&containertypes.Config{
			Image:        r.image,
			Cmd:          chromeArgs,
			Labels:       map[string]string{containerName: "1"},
			ExposedPorts: nat.PortSet{cdpPort: struct{}{}},
		},
		&containertypes.HostConfig{
			PortBindings: nat.PortMap{cdpPort: []nat.PortBinding{{HostIP: "127.0.0.1", HostPort: "0"}}},
			Resources:    containertypes.Resources{Memory: memoryLimit},
		},
		nil, nil, containerName,
	)
	if err != nil {
		return fmt.Errorf("creating the PDF renderer: %w", err)
	}
	addr, err := r.boot(ctx, resp.ID)
	if err != nil {
		r.remove(ctx, resp.ID)
		return err
	}
	r.containerID, r.addr = resp.ID, addr
	r.logger.Info("PDF renderer started", "container_id", resp.ID, "addr", addr)
	return nil
}

// boot starts the created sidecar and waits for its Chrome to take CDP.
func (r *Renderer) boot(ctx context.Context, id string) (string, error) {
	if err := r.api.ContainerStart(ctx, id, containertypes.StartOptions{}); err != nil {
		return "", fmt.Errorf("starting the PDF renderer: %w", err)
	}
	addr, err := r.address(ctx, id)
	if err != nil {
		return "", err
	}
	wait, cancel := context.WithTimeout(ctx, r.startupWait)
	defer cancel()
	for !r.ready(wait, addr) {
		select {
		case <-wait.Done():
			return "", fmt.Errorf("the PDF renderer's Chrome didn't come up: %w", wait.Err())
		case <-time.After(r.pollDelay):
		}
	}
	return addr, nil
}

// address is where the daemon reaches the sidecar's CDP port.
func (r *Renderer) address(ctx context.Context, id string) (string, error) {
	info, err := r.api.ContainerInspect(ctx, id)
	if err != nil {
		return "", fmt.Errorf("inspecting the PDF renderer: %w", err)
	}
	if info.NetworkSettings == nil {
		return "", fmt.Errorf("the PDF renderer has no network settings")
	}
	if r.inContainer {
		if n := info.NetworkSettings.Networks["bridge"]; n != nil && n.IPAddress != "" {
			return n.IPAddress + ":" + cdpPort.Port(), nil
		}
	}
	bindings := info.NetworkSettings.Ports[cdpPort]
	if len(bindings) == 0 {
		return "", fmt.Errorf("the PDF renderer's CDP port isn't published")
	}
	return "127.0.0.1:" + bindings[0].HostPort, nil
}

// remove force-removes the sidecar id, whatever ctx's state; r.mu is held.
func (r *Renderer) remove(ctx context.Context, id string) {
	err := r.api.ContainerRemove(context.WithoutCancel(ctx), id, containertypes.RemoveOptions{Force: true})
	if err != nil {
		r.logger.Warn("removing the PDF renderer", "container_id", id, "error", err)
	}
	if id == r.containerID {
		r.containerID, r.addr = "", ""
	}
}

// cdpReady reports whether Chrome answers CDP at addr: the image's port
// forwarder takes connections before Chrome does.
func cdpReady(ctx context.Context, addr string) bool {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://"+addr+"/json/version", nil)
	if err != nil {
		return false
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return false
	}
	resp.Body.Close()
	return resp.StatusCode == http.StatusOK
}
