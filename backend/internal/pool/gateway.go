package pool

import "context"

// CPAGateway is the thin transport boundary between cpa-pool and CLIProxyAPI Management API.
// It contains zero vendor-specific business rules so core pool, plan, inspection, and routing
// logic can be tested completely offline with FakeCPAGateway.
type CPAGateway interface {
	// Resource inventory reads
	ListAuthFiles(ctx context.Context) ([]RawAuthFile, error)
	GetManagementConfig(ctx context.Context) (map[string]any, error)

	// Credential configuration & CPA native operations
	ImportAuthFile(ctx context.Context, name string, content []byte) error
	DownloadAuthFile(ctx context.Context, name string) ([]byte, error)
	DeleteAuthFile(ctx context.Context, name string) error
	SetAuthStatus(ctx context.Context, req AuthStatusUpdate) error
	PatchAuthFields(ctx context.Context, req AuthFieldsPatch) error
	RefreshAuthFile(ctx context.Context, name, authIndex string) error
	ClearRoutingCooldown(ctx context.Context, authIndex string) error

	// Provider configuration writes
	PutProviderSection(ctx context.Context, section string, items []map[string]any) error

	// CPA v8 QuotaProvider plugin pass-through & generic authenticated proxy call
	FetchPluginQuota(ctx context.Context, authIndex, provider string) ([]byte, bool, error)
	ResetPluginQuota(ctx context.Context, authIndex, provider string) ([]byte, bool, error)
	ProxyAPICall(ctx context.Context, req ProxyAPICallRequest) (ProxyAPICallResponse, error)
}
