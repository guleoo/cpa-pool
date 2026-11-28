package pool

import (
	"context"
	"fmt"
	"net/http"
	"sync"
)

// FakeCPAGateway is an in-memory CPAGateway implementation for fast, hermetic unit tests.
type FakeCPAGateway struct {
	mu              sync.Mutex
	AuthFiles       []RawAuthFile
	AuthPayloads    map[string][]byte
	Config          map[string]any
	Refreshed       []string
	CooldownCleared []string
	PluginQuotaFn   func(ctx context.Context, authIndex, provider string) ([]byte, bool, error)
	PluginResetFn   func(ctx context.Context, authIndex, provider string) ([]byte, bool, error)
	ProxyAPICallFn  func(ctx context.Context, req ProxyAPICallRequest) (ProxyAPICallResponse, error)
}

func NewFakeCPAGateway() *FakeCPAGateway {
	return &FakeCPAGateway{
		AuthPayloads: map[string][]byte{},
		Config:       map[string]any{},
	}
}

func (f *FakeCPAGateway) ListAuthFiles(_ context.Context) ([]RawAuthFile, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := make([]RawAuthFile, len(f.AuthFiles))
	copy(out, f.AuthFiles)
	return out, nil
}

func (f *FakeCPAGateway) GetManagementConfig(_ context.Context) (map[string]any, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := make(map[string]any, len(f.Config))
	for k, v := range f.Config {
		out[k] = v
	}
	return out, nil
}

func (f *FakeCPAGateway) ImportAuthFile(_ context.Context, name string, content []byte) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.AuthPayloads[name] = append([]byte(nil), content...)
	return nil
}

func (f *FakeCPAGateway) DownloadAuthFile(_ context.Context, name string) ([]byte, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	b, ok := f.AuthPayloads[name]
	if !ok {
		return nil, fmt.Errorf("auth file %q not found", name)
	}
	return append([]byte(nil), b...), nil
}

func (f *FakeCPAGateway) DeleteAuthFile(_ context.Context, name string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	delete(f.AuthPayloads, name)
	kept := f.AuthFiles[:0]
	for _, a := range f.AuthFiles {
		if a.Name != name {
			kept = append(kept, a)
		}
	}
	f.AuthFiles = kept
	return nil
}

func (f *FakeCPAGateway) SetAuthStatus(_ context.Context, req AuthStatusUpdate) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	for i := range f.AuthFiles {
		if (req.AuthIndex != "" && f.AuthFiles[i].AuthIndex == req.AuthIndex) || (req.Name != "" && f.AuthFiles[i].Name == req.Name) {
			f.AuthFiles[i].Disabled = req.Disabled
			return nil
		}
	}
	return fmt.Errorf("auth %q/%q not found", req.Name, req.AuthIndex)
}

func (f *FakeCPAGateway) PatchAuthFields(_ context.Context, req AuthFieldsPatch) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	for i := range f.AuthFiles {
		if (req.AuthIndex != "" && f.AuthFiles[i].AuthIndex == req.AuthIndex) || (req.Name != "" && f.AuthFiles[i].Name == req.Name) {
			if f.AuthFiles[i].Raw == nil {
				f.AuthFiles[i].Raw = map[string]any{}
			}
			for k, v := range req.Fields {
				f.AuthFiles[i].Raw[k] = v
				if k == "note" {
					f.AuthFiles[i].Note = fmt.Sprint(v)
				}
				if k == "priority" {
					f.AuthFiles[i].Priority = int(mapInt64(v))
				}
			}
			return nil
		}
	}
	return fmt.Errorf("auth %q/%q not found", req.Name, req.AuthIndex)
}

func (f *FakeCPAGateway) RefreshAuthFile(_ context.Context, name, authIndex string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	key := authIndex
	if key == "" {
		key = name
	}
	f.Refreshed = append(f.Refreshed, key)
	return nil
}

func (f *FakeCPAGateway) ClearRoutingCooldown(_ context.Context, authIndex string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.CooldownCleared = append(f.CooldownCleared, authIndex)
	return nil
}

func (f *FakeCPAGateway) PutProviderSection(_ context.Context, section string, items []map[string]any) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	list := make([]any, len(items))
	for i, item := range items {
		list[i] = item
	}
	f.Config[section] = list
	return nil
}

func (f *FakeCPAGateway) FetchPluginQuota(ctx context.Context, authIndex, provider string) ([]byte, bool, error) {
	if f.PluginQuotaFn != nil {
		return f.PluginQuotaFn(ctx, authIndex, provider)
	}
	return nil, false, nil
}

func (f *FakeCPAGateway) ResetPluginQuota(ctx context.Context, authIndex, provider string) ([]byte, bool, error) {
	if f.PluginResetFn != nil {
		return f.PluginResetFn(ctx, authIndex, provider)
	}
	return nil, false, nil
}

func (f *FakeCPAGateway) ProxyAPICall(ctx context.Context, req ProxyAPICallRequest) (ProxyAPICallResponse, error) {
	if f.ProxyAPICallFn != nil {
		return f.ProxyAPICallFn(ctx, req)
	}
	return ProxyAPICallResponse{StatusCode: http.StatusNotImplemented}, nil
}
