package docker

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"

	protocol "github.com/antgpu/connector-protocol"
	"github.com/antgpu/connector/internal/securefs"
	pkgdocker "github.com/antgpu/connector/pkg/docker"
	"github.com/docker/docker/api/types/container"
	"github.com/docker/docker/client"
	"github.com/docker/docker/errdefs"
)

var (
	ErrIdleConflict = errors.New("idle workload conflicts with recorded or running state")
	idleWorkload    = make(chan struct{}, 1)
	idleTransitions = struct {
		sync.Mutex
		pulling   map[string]context.CancelFunc
		releasing map[string]bool
	}{pulling: make(map[string]context.CancelFunc), releasing: make(map[string]bool)}
	idleID     = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`)
	idleImage  = regexp.MustCompile(`^[^[:space:]@]+@sha256:[0-9a-f]{64}$`)
	idleLabels = regexp.MustCompile(`^--label ai\.antgpu\.runtime=openai --label ai\.antgpu\.runtime\.port=[0-9]{1,5}$`)
)

type idleRecord struct {
	Phase       string    `json:"phase"`
	Expires     time.Time `json:"expires_at"`
	ContainerID string    `json:"container_id,omitempty"`
}

func idlePath(dir, id string) (string, error) {
	if dir == "" || !idleID.MatchString(id) {
		return "", errors.New("idle workload requires a state directory and UUID")
	}
	return filepath.Join(dir, "idle-allocations", id+".json"), nil
}

func readIdle(path string) (idleRecord, error) {
	var state idleRecord
	data, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return state, nil
	}
	if err != nil {
		return state, err
	}
	err = json.Unmarshal(data, &state)
	return state, err
}

func writeIdle(path string, state idleRecord) error {
	dir := filepath.Dir(path)
	if err := securefs.PrivateDir(dir); err != nil {
		return err
	}
	data, err := json.Marshal(state)
	if err != nil {
		return err
	}
	file, err := os.CreateTemp(dir, ".idle-*")
	if err != nil {
		return err
	}
	defer os.Remove(file.Name())
	_, writeErr := file.Write(data)
	syncErr := file.Sync()
	closeErr := file.Close()
	if err = errors.Join(writeErr, syncErr, closeErr); err != nil {
		return err
	}
	return replaceIdleRecord(file.Name(), path)
}

func lockIdleWorkload(ctx context.Context) error {
	select {
	case idleWorkload <- struct{}{}:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func beginIdlePull(ctx context.Context, id string, expires time.Time) (context.Context, context.CancelFunc, error) {
	idleTransitions.Lock()
	defer idleTransitions.Unlock()
	if idleTransitions.releasing[id] {
		return nil, nil, ErrIdleConflict
	}
	pull, cancel := context.WithDeadline(ctx, expires)
	idleTransitions.pulling[id] = cancel
	return pull, func() {
		cancel()
		idleTransitions.Lock()
		delete(idleTransitions.pulling, id)
		idleTransitions.Unlock()
	}, nil
}

func allowIdleCreate(ctx context.Context, id string) error {
	idleTransitions.Lock()
	defer idleTransitions.Unlock()
	if err := ctx.Err(); err != nil {
		return err
	}
	if idleTransitions.releasing[id] {
		return ErrIdleConflict
	}
	// From here Docker may have accepted the create. Let its response settle
	// and leave ambiguous outcomes fenced by the durable start record.
	delete(idleTransitions.pulling, id)
	return nil
}

func signalIdleRelease(id string) {
	idleTransitions.Lock()
	defer idleTransitions.Unlock()
	idleTransitions.releasing[id] = true
	if cancel := idleTransitions.pulling[id]; cancel != nil {
		cancel()
	}
}

func completeIdleRelease(id string) {
	idleTransitions.Lock()
	defer idleTransitions.Unlock()
	delete(idleTransitions.releasing, id)
}

func (s *Service) StartIdle(ctx context.Context, dir, id string, expires time.Time, t protocol.Template, persistWeights bool, onPull func(PullProgress)) (string, error) {
	if runtime.GOOS != "linux" && runtime.GOOS != "windows" {
		return "", errors.New("idle workloads require Linux or Windows with Docker Desktop")
	}
	path, err := idlePath(dir, id)
	if err != nil {
		return "", err
	}
	if err = lockIdleWorkload(ctx); err != nil {
		return "", err
	}
	defer func() { <-idleWorkload }()
	if err = ctx.Err(); err != nil {
		return "", err
	}
	portText := t.DockerOptions[strings.LastIndex(t.DockerOptions, "=")+1:]
	port, portErr := strconv.Atoi(portText)
	if !expires.After(time.Now()) || time.Until(expires) > 60*time.Minute {
		return "", fmt.Errorf("%w: invalid allocation expiry", ErrIdleConflict)
	}
	if !idleImage.MatchString(t.ImagePath) ||
		!idleLabels.MatchString(t.DockerOptions) || portErr != nil || port < 1 || port > 65535 ||
		!t.IsPrivate || t.VRAMRequiredGB <= 0 || len(t.Ports) != 0 || len(t.PortMappings) != 0 ||
		(t.RuntimeKind != "" && t.RuntimeKind != protocol.TemplateRuntimeKindDocker) {
		return "", fmt.Errorf("%w: template does not meet idle workload requirements", ErrIdleConflict)
	}
	if persistWeights {
		if err := validateWeightCache(t); err != nil {
			return "", err
		}
	}
	record, err := readIdle(path)
	if err != nil {
		return "", err
	}
	if record.Phase == "released" || record.Phase == "releasing" {
		return "", fmt.Errorf("%w: allocation is being released or already released", ErrIdleConflict)
	}
	// A lost launch response can be adopted by its deterministic name. An
	// unresolved launch must never be submitted a second time.
	if record.Phase != "" {
		existing, err := s.idleContainer(ctx, id)
		if err != nil {
			return "", err
		}
		if existing == nil || existing.State == nil || !existing.State.Running ||
			(record.ContainerID != "" && existing.ID != record.ContainerID) || !record.Expires.Equal(expires) {
			return "", fmt.Errorf("%w: recorded launch cannot be adopted", ErrIdleConflict)
		}
		return existing.ID, writeIdle(path, idleRecord{"active", expires, existing.ID})
	}
	launch, stop, err := beginIdlePull(ctx, id, expires)
	if err != nil {
		return "", err
	}
	defer stop()
	cli, err := s.newClient()
	if err != nil {
		return "", err
	}
	defer cli.Close()
	if err := checkIdleManagedWorkloads(launch, cli); err != nil {
		return "", err
	}
	if existing, err := s.idleContainer(launch, id); err != nil || existing != nil {
		return "", fmt.Errorf("check for existing idle container: %w", errors.Join(err, ErrIdleConflict))
	}
	containerID, err := pkgdocker.LaunchContainerWithOptions(launch, t, onPull, pkgdocker.LaunchOptions{
		IdleAllocationID:   id,
		PersistIdleWeights: persistWeights,
		BeforeCreate: func() error {
			// Recheck platform-managed workloads after the image pull.
			if err := checkIdleManagedWorkloads(launch, cli); err != nil {
				return err
			}
			if err := allowIdleCreate(launch, id); err != nil {
				return err
			}
			return writeIdle(path, idleRecord{"starting", expires, ""})
		},
		AfterCreate: func(containerID string) error {
			return writeIdle(path, idleRecord{"starting", expires, containerID})
		},
	})
	if err != nil {
		return "", err
	}
	return containerID, writeIdle(path, idleRecord{"active", expires, containerID})
}

func checkIdleManagedWorkloads(ctx context.Context, cli *client.Client) error {
	running, err := pkgdocker.ListContainers(ctx, cli, false, nil)
	if err != nil {
		return fmt.Errorf("check idle capacity against managed workloads: %w", err)
	}
	if len(running) != 0 {
		return fmt.Errorf("%w: another AntGPU-managed Docker workload is running", ErrIdleConflict)
	}
	return nil
}

func (s *Service) idleContainer(ctx context.Context, id string) (*container.InspectResponse, error) {
	cli, err := s.newClient()
	if err != nil {
		return nil, err
	}
	defer cli.Close()
	existing, err := cli.ContainerInspect(ctx, "antgpu-idle-"+id)
	if errdefs.IsNotFound(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if existing.ContainerJSONBase == nil || existing.ID == "" || existing.Config == nil || existing.Config.Labels["antgpu.idle_allocation_id"] != id ||
		existing.Config.Labels["managed-by"] != "template-manager" {
		return nil, ErrIdleConflict
	}
	return &existing, nil
}

func (s *Service) ReleaseIdle(ctx context.Context, dir, id string) error {
	path, err := idlePath(dir, id)
	if err != nil {
		return err
	}
	signalIdleRelease(id)
	if err = lockIdleWorkload(ctx); err != nil {
		return err
	}
	defer func() { <-idleWorkload }()
	if err = ctx.Err(); err != nil {
		return err
	}
	if err = s.releaseIdleLocked(ctx, path, id); err != nil {
		return err
	}
	completeIdleRelease(id)
	return nil
}

func (s *Service) releaseIdleLocked(ctx context.Context, path, id string) error {
	record, err := readIdle(path)
	if err != nil {
		return err
	}
	if record.Phase == "released" {
		return nil
	}
	ambiguous := (record.Phase == "starting" && record.ContainerID == "") || record.ContainerID == "unknown"
	if ambiguous {
		record.ContainerID = "unknown"
	}
	record.Phase = "releasing"
	if err = writeIdle(path, record); err != nil {
		return err
	}
	existing, err := s.idleContainer(ctx, id)
	if err != nil {
		return err
	}
	if ambiguous && existing == nil {
		return fmt.Errorf("%w: launch was interrupted and no owned container is observable", ErrIdleConflict)
	}
	if existing != nil {
		if record.ContainerID != "" && record.ContainerID != "unknown" && record.ContainerID != existing.ID {
			return ErrIdleConflict
		}
		record.ContainerID = existing.ID
		if err = writeIdle(path, record); err != nil {
			return err
		}
		if err = s.RemoveContainer(ctx, existing.ID, true, true); err != nil && !errdefs.IsNotFound(err) {
			return err
		}
		if current, err := s.idleContainer(ctx, id); err != nil || current != nil {
			return errors.Join(err, ErrIdleConflict)
		}
	}
	record.Phase = "released"
	return writeIdle(path, record)
}

func (s *Service) SweepIdle(ctx context.Context, dir string) {
	if (runtime.GOOS != "linux" && runtime.GOOS != "windows") || dir == "" {
		return
	}
	ticker := time.NewTicker(5 * time.Second)
	defer ticker.Stop()
	for {
		s.sweepIdleOnce(ctx, dir)
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

func (s *Service) sweepIdleOnce(ctx context.Context, dir string) {
	entries, err := os.ReadDir(filepath.Join(dir, "idle-allocations"))
	if err != nil {
		return
	}
	for _, entry := range entries {
		id := entry.Name()
		if len(id) != 41 || id[36:] != ".json" {
			continue
		}
		id = id[:36]
		path, err := idlePath(dir, id)
		if err != nil {
			continue
		}
		record, err := readIdle(path)
		if err == nil && record.Phase != "released" && (record.Phase == "releasing" || (!record.Expires.IsZero() && !record.Expires.After(time.Now()))) {
			release, cancel := context.WithTimeout(ctx, 10*time.Second)
			_ = s.ReleaseIdle(release, dir, id)
			cancel()
		}
	}
}
