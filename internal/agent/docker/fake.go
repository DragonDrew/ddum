package docker

import (
	"context"
	"fmt"
	"sort"
	"sync"

	"github.com/DragonDrew/ddum/internal/protocol"
)

// Fake is an in-memory Engine for tests.
type Fake struct {
	mu         sync.Mutex
	EngineInfo protocol.DockerInfo
	List       []Container
	Images     map[string]Image
	Err        error // returned by every call when set
	Tags       []string
	// DigestIDs makes image IDs registry digests, like the containerd store.
	DigestIDs bool
	// TagErr, when set, is returned by Tag for the target TagErrFor.
	TagErr    error
	TagErrFor string
	// RemoveUntagged makes Untag behave like Docker: removing an image's last
	// tag removes the image (its ID key) unless a container uses it.
	RemoveUntagged bool
	// Sizes are the image sizes ImageDiskUsage adds up, by image ID.
	Sizes map[string]int64
	// Helpers are the helpers started, by ID: their command. Running lists
	// the container IDs ContainerRunning reports as running.
	Helpers map[string][]string
	Running map[string]bool
	// Output is what Logs returns, by container ID.
	Output map[string]string
}

var _ Engine = (*Fake)(nil)

// Info implements Engine.
func (f *Fake) Info(context.Context) (protocol.DockerInfo, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.EngineInfo, f.Err
}

// Containers implements Engine.
func (f *Fake) Containers(context.Context) ([]Container, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.Err != nil {
		return nil, f.Err
	}
	return append([]Container(nil), f.List...), nil
}

// Image implements Engine.
func (f *Fake) Image(_ context.Context, id string) (Image, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.Err != nil {
		return Image{}, f.Err
	}
	img, ok := f.Images[id]
	if !ok {
		return Image{}, ErrNotFound
	}
	if f.RemoveUntagged {
		img.RepoTags = f.refsLocked(img.ID)
	}
	return img, nil
}

// ImageIDIsDigest implements Engine.
func (f *Fake) ImageIDIsDigest(context.Context) (bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.DigestIDs, f.Err
}

// Set replaces the container list and images under the lock.
func (f *Fake) Set(list []Container, images map[string]Image) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.List = list
	f.Images = images
}

// Tag implements Engine: the target name resolves to the source image.
func (f *Fake) Tag(_ context.Context, source, target string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.Err != nil {
		return f.Err
	}
	if f.TagErr != nil && target == f.TagErrFor {
		return f.TagErr
	}
	img, ok := f.Images[source]
	if !ok {
		return ErrNotFound
	}
	if f.Images == nil {
		f.Images = map[string]Image{}
	}
	f.Images[target] = img
	f.Tags = append(f.Tags, source+" -> "+target)
	return nil
}

// Update applies fn to the container list under the lock.
func (f *Fake) Update(fn func(list []Container, images map[string]Image) ([]Container, map[string]Image)) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.List, f.Images = fn(f.List, f.Images)
}

// Untag implements Engine.
func (f *Fake) Untag(_ context.Context, ref string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	img, ok := f.Images[ref]
	delete(f.Images, ref)
	f.Tags = append(f.Tags, "untag "+ref)
	if ok && f.RemoveUntagged && ref != img.ID && len(f.refsLocked(img.ID)) == 0 && !f.usedLocked(img.ID) {
		delete(f.Images, img.ID)
	}
	return nil
}

// ImageDiskUsage implements Engine: the Sizes of the distinct images still
// present.
func (f *Fake) ImageDiskUsage(context.Context) (int64, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.Err != nil {
		return 0, f.Err
	}
	seen := map[string]bool{}
	var total int64
	for _, img := range f.Images {
		if !seen[img.ID] {
			seen[img.ID] = true
			total += f.Sizes[img.ID]
		}
	}
	return total, nil
}

// refsLocked lists the tags (keys other than IDs) naming image id.
func (f *Fake) refsLocked(id string) []string {
	var out []string
	for k, img := range f.Images {
		if img.ID == id && k != id {
			out = append(out, k)
		}
	}
	sort.Strings(out)
	return out
}

// usedLocked reports whether a container, in any state, runs image id.
func (f *Fake) usedLocked(id string) bool {
	for _, c := range f.List {
		if c.ImageID == id {
			return true
		}
	}
	return false
}

// StartHelper implements Engine.
func (f *Fake) StartHelper(_ context.Context, from string, cmd []string, _ map[string]string) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.Err != nil {
		return "", f.Err
	}
	if f.Helpers == nil {
		f.Helpers = map[string][]string{}
	}
	id := fmt.Sprintf("helper-%d", len(f.Helpers)+1)
	f.Helpers[id] = cmd
	if f.Running == nil {
		f.Running = map[string]bool{}
	}
	f.Running[id] = true
	return id, nil
}

// Logs implements Engine.
func (f *Fake) Logs(_ context.Context, id string, _ int) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.Output[id], f.Err
}

// ContainerRunning implements Engine.
func (f *Fake) ContainerRunning(_ context.Context, id string) (bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.Running[id], f.Err
}
