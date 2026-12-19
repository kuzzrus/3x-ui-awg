package service

import (
	"context"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/xtls/xray-core/app/proxyman/command"
	statsService "github.com/xtls/xray-core/app/stats/command"
	"google.golang.org/grpc"

	"github.com/mhsanaei/3x-ui/v3/internal/database"
	"github.com/mhsanaei/3x-ui/v3/internal/database/model"
	panelruntime "github.com/mhsanaei/3x-ui/v3/internal/web/runtime"
	"github.com/mhsanaei/3x-ui/v3/internal/xray"
)

// addCountingCoreAPI answers the core's API like the other restart tests do and
// counts the AddUser operations it is given, by email.
type addCountingCoreAPI struct {
	mu   sync.Mutex
	adds map[string]int
	addr string
}

func (a *addCountingCoreAPI) added(email string) int {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.adds[email]
}

func startAddCountingCoreAPI(t *testing.T, tag string) *addCountingCoreAPI {
	t.Helper()
	listener, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	api := &addCountingCoreAPI{adds: map[string]int{}, addr: listener.Addr().String()}
	core := grpc.NewServer(grpc.UnaryInterceptor(func(_ context.Context, req any, _ *grpc.UnaryServerInfo, _ grpc.UnaryHandler) (any, error) {
		switch req := req.(type) {
		case *statsService.SysStatsRequest:
			return &statsService.SysStatsResponse{}, nil
		case *command.AlterInboundRequest:
			if req.Tag != tag {
				return nil, fmt.Errorf("unexpected inbound %q", req.Tag)
			}
			if req.Operation != nil {
				if op, err := req.Operation.GetInstance(); err == nil {
					if add, ok := op.(*command.AddUserOperation); ok {
						api.mu.Lock()
						api.adds[add.GetUser().GetEmail()]++
						api.mu.Unlock()
					}
				}
			}
			return &command.AlterInboundResponse{}, nil
		}
		return nil, fmt.Errorf("unexpected gRPC request %T", req)
	}))
	command.RegisterHandlerServiceServer(core, command.UnimplementedHandlerServiceServer{})
	statsService.RegisterStatsServiceServer(core, statsService.UnimplementedStatsServiceServer{})
	go func() { _ = core.Serve(listener) }()
	t.Cleanup(core.Stop)
	return api
}

// pausingConfigTestCore is the fake core with a pause in its config test, the step between a
// restart's build and its stop: while "armed" exists it writes "reached" and waits for "release".
func pausingConfigTestCore(t *testing.T, gate string) string {
	t.Helper()
	script := fakeXrayCore("26.10.21", true)
	const marker = "|| exit 98; "
	if strings.Count(script, marker) != 1 {
		t.Fatal("the fake core no longer has the config test branch that this test pauses")
	}
	pause := fmt.Sprintf("if [ -e %q ]; then : > %q; while [ ! -e %q ]; do sleep 0.02; done; fi; ",
		filepath.Join(gate, "armed"), filepath.Join(gate, "reached"), filepath.Join(gate, "release"))
	return strings.Replace(script, marker, marker+pause, 1)
}

type replacedCoreFixture struct {
	gate     string
	inbound  *model.Inbound
	existing model.Client
	api      *addCountingCoreAPI
	before   *xray.Process
	service  *XrayService
}

// startReplacedCoreFixture runs a core with one client on a local inbound, with the panel's
// own runtime wired to it, ready for a restart that the test can hold open.
func startReplacedCoreFixture(t *testing.T) *replacedCoreFixture {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("the fake core is a shell script")
	}
	setupConflictDB(t)

	wasStopped := isManuallyStopped.Swap(false)
	wasPending := pendingXraySessionDrop.Swap(false)
	ordinaryPending := pendingXrayRestart.Swap(nil)
	wasReconcile := isNeedXrayReconcile.Swap(false)
	t.Cleanup(func() {
		isManuallyStopped.Store(wasStopped)
		pendingXraySessionDrop.Store(wasPending)
		pendingXrayRestart.Store(ordinaryPending)
		isNeedXrayReconcile.Store(wasReconcile)
	})

	fx := &replacedCoreFixture{gate: t.TempDir(), service: new(XrayService)}
	t.Setenv("XUI_BIN_FOLDER", t.TempDir())
	t.Setenv("XUI_LOG_FOLDER", t.TempDir())
	if err := os.WriteFile(xray.GetBinaryPath(), []byte(pausingConfigTestCore(t, fx.gate)), 0o755); err != nil {
		t.Fatal(err)
	}

	fx.existing = model.Client{Email: "existing@test", Enable: true, ID: "00000000-0000-4000-8000-000000000001"}
	fx.inbound = &model.Inbound{
		UserId: 1, Tag: "replaced-core", Port: freeLoopbackPort(t), Enable: true, Protocol: model.VLESS,
		Settings: clientsSettings(t, []model.Client{fx.existing}), StreamSettings: `{"network":"tcp"}`,
	}
	if err := database.GetDB().Create(fx.inbound).Error; err != nil {
		t.Fatal(err)
	}
	if err := (&ClientService{}).SyncInbound(nil, fx.inbound.Id, []model.Client{fx.existing}); err != nil {
		t.Fatal(err)
	}

	fx.api = startAddCountingCoreAPI(t, fx.inbound.Tag)
	t.Setenv("TESTXRAY_API_FORWARD_ADDR", fx.api.addr)
	useFreeXrayAPIPort(t)
	fx.before = startFakeCore(t)
	oldManager := panelruntime.GetManager()
	panelruntime.SetManager(panelruntime.NewManager(fx.service.LocalRuntimeDeps()))
	t.Cleanup(func() { panelruntime.SetManager(oldManager) })
	return fx
}

// restartHeldAfterItsBuild starts a forced restart and returns once it sits in the config test,
// after its build and before it stops the core. The returned func lets it go on and waits for it.
func (fx *replacedCoreFixture) restartHeldAfterItsBuild(t *testing.T) (finish func()) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(fx.gate, "armed"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	restarted := make(chan error, 1)
	go func() { restarted <- fx.service.RestartXrayFrom(true, XrayOriginManual) }()
	for deadline := time.Now().Add(20 * time.Second); ; time.Sleep(10 * time.Millisecond) {
		if _, err := os.Stat(filepath.Join(fx.gate, "reached")); err == nil {
			break
		}
		select {
		case err := <-restarted:
			t.Fatalf("the restart ended before its config test paused: %v", err)
		default:
		}
		if time.Now().After(deadline) {
			t.Fatal("the restart never reached its config test")
		}
	}
	return func() {
		t.Helper()
		if err := os.WriteFile(filepath.Join(fx.gate, "release"), nil, 0o600); err != nil {
			t.Fatal(err)
		}
		select {
		case err := <-restarted:
			if err != nil {
				t.Fatalf("restart: %v", err)
			}
		case <-time.After(30 * time.Second):
			t.Fatal("the restart did not finish")
		}
		if after := XrayProcess(); after == fx.before || after == nil || !after.IsRunning() || fx.before.IsRunning() {
			t.Fatal("the restart did not replace the core")
		}
	}
}

// A client created between a restart's build and its stop reaches the old core, which is then stopped,
// and the new core starts from a config that predates it: the restart must leave a reconcile behind.
func TestClientCreatedWhileTheCoreIsReplacedReachesTheNewCore(t *testing.T) {
	fx := startReplacedCoreFixture(t)
	finish := fx.restartHeldAfterItsBuild(t)

	late := model.Client{Email: "late@test", Enable: true, ID: "00000000-0000-4000-8000-000000000002"}
	needRestart, err := (&ClientService{}).Create(&InboundService{}, &ClientCreatePayload{Client: late, InboundIds: []int{fx.inbound.Id}})
	if err != nil {
		t.Fatal(err)
	}
	if needRestart || fx.api.added(late.Email) != 1 {
		t.Fatalf("the add did not reach the running core: needRestart=%t, AddUser calls=%d", needRestart, fx.api.added(late.Email))
	}
	finish()

	fx.service.ApplyPendingRestart()
	if got := fx.api.added(late.Email); got < 2 {
		t.Fatalf("the core that replaced the old one never received the client created while it was built: AddUser calls=%d", got)
	}
}

// Nothing was added while the restart ran, so it leaves nothing to reconcile.
func TestRestartWithoutAClientAddedMeanwhileLeavesNoReconcile(t *testing.T) {
	fx := startReplacedCoreFixture(t)
	finish := fx.restartHeldAfterItsBuild(t)
	finish()

	if isNeedXrayReconcile.Load() {
		t.Fatal("a restart that overlapped no client change asked for a reconcile")
	}
}

// A cutoff restart builds its config before the restart counts the core's additions, so a client
// created in between is missed unless the count was taken before that build.
func TestClientCreatedWhileACutoffBuildsItsConfigReachesTheNewCore(t *testing.T) {
	fx := startReplacedCoreFixture(t)
	disabled := fx.existing
	disabled.Enable = false
	if err := database.GetDB().Model(fx.inbound).Update("settings", clientsSettings(t, []model.Client{disabled})).Error; err != nil {
		t.Fatal(err)
	}
	if err := (&ClientService{}).SyncInbound(nil, fx.inbound.Id, []model.Client{disabled}); err != nil {
		t.Fatal(err)
	}

	late := model.Client{Email: "late@test", Enable: true, ID: "00000000-0000-4000-8000-000000000002"}
	created := false
	hook := func() {
		needRestart, err := (&ClientService{}).Create(&InboundService{}, &ClientCreatePayload{Client: late, InboundIds: []int{fx.inbound.Id}})
		if err != nil || needRestart || fx.api.added(late.Email) != 1 {
			t.Errorf("the add did not reach the running core: error=%v needRestart=%t AddUser calls=%d", err, needRestart, fx.api.added(late.Email))
		}
		created = true
	}
	afterDepletionConfigBuilt.Store(&hook)
	t.Cleanup(func() { afterDepletionConfigBuilt.Store(nil) })

	if err := fx.service.DropDepletedSessions([]string{fx.existing.Email}); err != nil {
		t.Fatal(err)
	}
	if !created {
		t.Fatal("the cutoff did not build a config")
	}
	if after := XrayProcess(); after == fx.before || after == nil || !after.IsRunning() || fx.before.IsRunning() {
		t.Fatal("the cutoff did not replace the core")
	}

	fx.service.ApplyPendingRestart()
	if got := fx.api.added(late.Email); got < 2 {
		t.Fatalf("the core that the cutoff started never received the client created while its config was built: AddUser calls=%d", got)
	}
}
