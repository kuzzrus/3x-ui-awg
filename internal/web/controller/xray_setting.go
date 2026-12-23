package controller

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/mhsanaei/3x-ui/v3/internal/logger"
	"github.com/mhsanaei/3x-ui/v3/internal/openvpn"
	piaprotocol "github.com/mhsanaei/3x-ui/v3/internal/pia"
	"github.com/mhsanaei/3x-ui/v3/internal/util/common"
	"github.com/mhsanaei/3x-ui/v3/internal/util/json_util"
	"github.com/mhsanaei/3x-ui/v3/internal/util/link"
	"github.com/mhsanaei/3x-ui/v3/internal/web/service"
	"github.com/mhsanaei/3x-ui/v3/internal/web/service/integration"
	"github.com/mhsanaei/3x-ui/v3/internal/web/service/outbound"
	"github.com/mhsanaei/3x-ui/v3/internal/wireproxy"
	"github.com/mhsanaei/3x-ui/v3/internal/xray"

	"github.com/gin-gonic/gin"
)

// XraySettingController handles Xray configuration and settings operations.
type XraySettingController struct {
	XraySettingService          service.XraySettingService
	SettingService              service.SettingService
	InboundService              service.InboundService
	OutboundService             outbound.OutboundService
	XrayService                 service.XrayService
	WarpService                 integration.WarpService
	NordService                 integration.NordService
	TorService                  integration.TorService
	PsiphonService              integration.PsiphonService
	NaiveProxyService           integration.NaiveProxyService
	WireproxyService            integration.WireproxyService
	FrontProxyService           integration.FrontProxyService
	FrontProxyPathService       service.FrontProxyPathService
	PortGuardService            service.PortGuardService
	AdGuardService              integration.AdGuardService
	PiaService                  *integration.PiaService
	OutboundSubscriptionService service.OutboundSubscriptionService
	GeodataService              service.GeodataService
	MasterRoutingService        service.MasterRoutingService
}

// NewXraySettingController creates a new XraySettingController and initializes its routes.
func NewXraySettingController(g *gin.RouterGroup) *XraySettingController {
	a := &XraySettingController{PiaService: integration.NewPiaService()}
	a.OutboundService.OpenVPN = a.XrayService.OpenVPNManager()
	a.initRouter(g)
	return a
}

// initRouter sets up the routes for Xray settings management.
func (a *XraySettingController) initRouter(g *gin.RouterGroup) {
	g = g.Group("/xray")
	g.GET("/getDefaultJsonConfig", a.getDefaultXrayConfig)
	g.GET("/getOutboundsTraffic", a.getOutboundsTraffic)
	g.GET("/getXrayResult", a.getXrayResult)
	g.GET("/openvpnStatus", a.getOpenVPNStatus)

	g.POST("/", a.getXraySetting)
	g.POST("/warp/:action", a.warp)
	g.POST("/nord/:action", a.nord)
	// The installs behind these routes run for minutes, past the server's 30 second WriteTimeout.
	g.POST("/tor/:action", allowSlowAction, a.tor)
	g.POST("/psiphon/:action", allowSlowAction, a.psiphon)
	g.POST("/psiphon/config/upload", a.psiphonConfigUpload)
	g.POST("/naiveproxy/:action", allowSlowAction, a.naiveProxy)
	g.POST("/wireproxy/:action", allowSlowAction, a.wireproxy)
	g.POST("/frontproxy/:action", a.frontProxy)
	g.POST("/frontproxy/decoy/upload", allowSlowUpload, a.frontProxyDecoyUpload)
	g.GET("/frontproxy/pathRoutes", a.getFrontProxyPathRoutes)
	g.POST("/frontproxy/pathRoutes", a.setFrontProxyPathRoutes)
	g.GET("/portguard", a.portGuardStatus)
	g.POST("/portguard/plan", a.portGuardPlan)
	g.POST("/portguard/apply", a.portGuardApply)
	g.POST("/portguard/confirm", a.portGuardConfirm)
	g.POST("/portguard/rollback", a.portGuardRollback)
	g.POST("/adguard/:action", allowSlowAction, a.adGuard)
	g.POST("/pia/:action", a.pia)
	g.POST("/update", allowSlowAction, a.updateSetting)
	g.POST("/resetOutboundsTraffic", a.resetOutboundsTraffic)
	g.POST("/parseOutboundLink", a.parseOutboundLink)
	g.POST("/testOutbound", a.testOutbound)
	g.POST("/testOutbounds", a.testOutbounds)
	g.POST("/openvpnPreflight", a.openVPNPreflight)
	g.POST("/reconnectOpenVPN", a.reconnectOpenVPN)
	g.POST("/balancerStatus", a.balancerStatus)
	g.POST("/balancerOverride", a.balancerOverride)
	g.POST("/routeTest", a.routeTest)
	g.GET("/masterRouting", a.listMasterRouting)
	g.POST("/masterRouting", a.acceptMasterRouting)
	g.POST("/masterRouting/remove", a.removeMasterRouting)

	g.GET("/psiphon/regions", a.psiphonRegions)
	g.GET("/psiphon/countries", a.psiphonCountries)
	g.POST("/psiphon/countries/:action", a.psiphonCountry)
	g.GET("/psiphon/scan", a.psiphonScan)
	g.POST("/psiphon/scan/:action", a.psiphonScanAction)

	g.GET("/geodata/files", a.geodataFiles)
	g.GET("/geodata/categories", a.geodataCategories)
	g.GET("/geodata/entries", a.geodataEntries)
	g.POST("/geodata/validate", a.geodataValidate)

	// Outbound subscription (remote outbound lists)
	g.GET("/outbound-subs", a.listOutboundSubs)
	g.POST("/outbound-subs", a.createOutboundSub)
	g.POST("/outbound-subs/:id/refresh", a.refreshOutboundSub)
	g.POST("/outbound-subs/:id/move", a.moveOutboundSub)
	g.POST("/outbound-subs/:id", a.updateOutboundSub)
	g.DELETE("/outbound-subs/:id", a.deleteOutboundSub)
	g.POST("/outbound-subs/:id/del", a.deleteOutboundSub) // POST alias for clients that can't send DELETE
	g.POST("/outbound-subs/parse", a.parseOutboundSubURL) // preview without saving
}

// getXraySetting retrieves the Xray configuration template, inbound tags, and outbound test URL.
func (a *XraySettingController) getXraySetting(c *gin.Context) {
	xraySetting, err := a.SettingService.GetXrayConfigTemplate()
	if err != nil {
		jsonMsg(c, I18nWeb(c, "pages.settings.toasts.getSettings"), err)
		return
	}
	// Older versions of this handler embedded the raw DB value as
	// `xraySetting` in the response without checking if the value
	// already had that wrapper shape. When the frontend saved it
	// back through the textarea verbatim, the wrapper got persisted
	// and every subsequent save nested another layer, which is what
	// eventually produced the blank Xray Settings page in #4059.
	// Strip any such wrapper here, and heal the DB if we found one so
	// the next read is O(1) instead of climbing the same pile again.
	if unwrapped := service.UnwrapXrayTemplateConfig(xraySetting); unwrapped != xraySetting {
		// A concurrent edit wins over best-effort repair.
		_ = a.XraySettingService.SaveXraySettingIfCurrent(c.Request.Context(), xraySetting, unwrapped)
		xraySetting = unwrapped
	}
	inboundTags, err := a.InboundService.GetInboundTags()
	if err != nil {
		jsonMsg(c, I18nWeb(c, "pages.settings.toasts.getSettings"), err)
		return
	}
	clientReverseTags, err := a.InboundService.GetClientReverseTags()
	if err != nil {
		clientReverseTags = "[]"
	}
	outboundTestUrl, _ := a.SettingService.GetXrayOutboundTestUrl()
	if outboundTestUrl == "" {
		outboundTestUrl = "https://www.google.com/generate_204"
	}
	speedDownloadUrl, _ := a.SettingService.GetXraySpeedDownloadUrl()
	if speedDownloadUrl == "" {
		speedDownloadUrl = "https://proof.ovh.net/files/1Gb.dat"
	}
	speedUploadUrl, _ := a.SettingService.GetXraySpeedUploadUrl()
	if speedUploadUrl == "" {
		speedUploadUrl = "https://speed.cloudflare.com/__up"
	}
	xrayResponse := map[string]any{
		"xraySetting":       json.RawMessage(xraySetting),
		"inboundTags":       json.RawMessage(inboundTags),
		"clientReverseTags": json.RawMessage(clientReverseTags),
		"openvpnEnabled":    openvpn.ExperimentalEnabled(),
		"openvpnStatuses":   a.XrayService.OpenVPNManager().Statuses(),
		"outboundTestUrl":   outboundTestUrl,
		"speedDownloadUrl":  speedDownloadUrl,
		"speedUploadUrl":    speedUploadUrl,
		"geodataSources":    service.StandardGeodataSources(),
	}

	if stats := service.AdGuardImportStats(xraySetting); len(stats) > 0 {
		xrayResponse["adGuardStats"] = stats
	}

	// Surface subscription outbounds (and their tags) so the frontend can:
	// - show them as read-only items in the Outbounds tab
	// - let users pick them in balancers and routing rules
	// These are not part of the editable template; they are injected at runtime.
	if subObs, err := a.OutboundSubscriptionService.AllActiveOutbounds(); err == nil && len(subObs) > 0 {
		xrayResponse["subscriptionOutbounds"] = subObs
	}
	if subTags, err := a.OutboundSubscriptionService.AllActiveOutboundTags(); err == nil && len(subTags) > 0 {
		xrayResponse["subscriptionOutboundTags"] = subTags
	}
	result, err := json.Marshal(xrayResponse)
	if err != nil {
		jsonMsg(c, I18nWeb(c, "pages.settings.toasts.getSettings"), err)
		return
	}
	jsonObj(c, string(result), nil)
}

func (a *XraySettingController) reconnectOpenVPN(c *gin.Context) {
	err := a.XrayService.OpenVPNManager().Reconnect(c.PostForm("tag"))
	jsonMsg(c, I18nWeb(c, "pages.xray.openvpnReconnect"), err)
}

func (a *XraySettingController) getOpenVPNStatus(c *gin.Context) {
	jsonObj(c, a.XrayService.OpenVPNManager().Statuses(), nil)
}

func (a *XraySettingController) openVPNPreflight(c *gin.Context) {
	c.Header("Cache-Control", "no-store")
	if !openvpn.ExperimentalEnabled() {
		jsonObj(c, nil, errors.New("managed OpenVPN is disabled"))
		return
	}
	// A JSON escape can consume six bytes per input byte. Leave room for the
	// two bounded credential fields and the rest of the JSON object.
	body := http.MaxBytesReader(c.Writer, c.Request.Body, 6*openvpn.MaxProfileBytes+4096)
	raw, err := io.ReadAll(body)
	defer clear(raw)
	var settings openvpn.Settings
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	if err != nil || !utf8.Valid(raw) || !json.Valid(raw) || decoder.Decode(&settings) != nil {
		jsonObj(c, nil, errors.New("invalid OpenVPN preflight request"))
		return
	}
	jsonObj(c, openvpn.Preflight(settings), nil)
}

// updateSetting updates the Xray configuration settings and applies them to
// the running core right away — through the gRPC API when only inbounds,
// outbounds or routing rules changed, with a process restart otherwise.
func (a *XraySettingController) updateSetting(c *gin.Context) {
	xraySetting := c.PostForm("xraySetting")
	if err := a.XraySettingService.SaveXraySettingContext(c.Request.Context(), xraySetting); err != nil {
		jsonMsg(c, I18nWeb(c, "pages.settings.toasts.modifySettings"), err)
		return
	}
	outboundTestUrl := c.PostForm("outboundTestUrl")
	if outboundTestUrl == "" {
		outboundTestUrl = "https://www.google.com/generate_204"
	}
	if err := a.SettingService.SetXrayOutboundTestUrl(outboundTestUrl); err != nil {
		jsonMsg(c, I18nWeb(c, "pages.settings.toasts.modifySettings"), err)
		return
	}
	speedDownloadUrl := c.PostForm("speedDownloadUrl")
	if speedDownloadUrl == "" {
		speedDownloadUrl = "https://proof.ovh.net/files/1Gb.dat"
	}
	if err := a.SettingService.SetXraySpeedDownloadUrl(speedDownloadUrl); err != nil {
		jsonMsg(c, I18nWeb(c, "pages.settings.toasts.modifySettings"), err)
		return
	}
	speedUploadUrl := c.PostForm("speedUploadUrl")
	if speedUploadUrl == "" {
		speedUploadUrl = "https://speed.cloudflare.com/__up"
	}
	if err := a.SettingService.SetXraySpeedUploadUrl(speedUploadUrl); err != nil {
		jsonMsg(c, I18nWeb(c, "pages.settings.toasts.modifySettings"), err)
		return
	}
	// Only reconcile a running core; a manually stopped xray stays stopped.
	if a.XrayService.IsXrayRunning() {
		err := a.XrayService.RestartXray(false)
		// The save did not fail: the core takes the config once its database is on disk.
		if errors.Is(err, service.ErrGeofileDownloading) {
			jsonMsg(c, I18nWeb(c, "pages.settings.toasts.geofileDownloading"), nil)
			return
		}
		if err != nil {
			jsonMsg(c, I18nWeb(c, "pages.settings.toasts.modifySettings"), err)
			return
		}
	}
	jsonMsg(c, I18nWeb(c, "pages.settings.toasts.modifySettings"), nil)
}

// getDefaultXrayConfig retrieves the default Xray configuration.
func (a *XraySettingController) getDefaultXrayConfig(c *gin.Context) {
	defaultJsonConfig, err := a.SettingService.GetDefaultXrayConfig()
	if err != nil {
		jsonMsg(c, I18nWeb(c, "pages.settings.toasts.getSettings"), err)
		return
	}
	jsonObj(c, defaultJsonConfig, nil)
}

// getXrayResult retrieves the current Xray service result.
func (a *XraySettingController) getXrayResult(c *gin.Context) {
	jsonObj(c, a.XrayService.GetXrayResult(), nil)
}

// warp handles Warp-related operations based on the action parameter.
func (a *XraySettingController) warp(c *gin.Context) {
	action := c.Param("action")
	var resp string
	var err error
	switch action {
	case "data":
		resp, err = a.WarpService.GetWarpData()
	case "del":
		err = a.WarpService.DelWarpData()
	case "config":
		resp, err = a.WarpService.GetWarpConfig()
	case "reg":
		skey := c.PostForm("privateKey")
		pkey := c.PostForm("publicKey")
		resp, err = a.WarpService.RegWarp(skey, pkey)
	case "regMasque":
		resp, err = a.WarpService.RegWarpMasque()
	case "changeIp":
		resp, err = a.WarpService.ChangeWarpIP()
		if err == nil {
			a.XrayService.SetToNeedRestart()
			// Restart the auto-update clock so a scheduled rotation
			// doesn't fire right after this manual one.
			err = a.SettingService.SetWarpLastUpdate(time.Now().Unix())
		}
	case "license":
		license := c.PostForm("license")
		resp, err = a.WarpService.SetWarpLicense(license)
	case "interval":
		interval, convErr := strconv.Atoi(c.PostForm("interval"))
		if convErr != nil || interval < 0 {
			err = common.NewError("invalid warp update interval")
		} else if err = a.SettingService.SetWarpUpdateInterval(interval); err == nil && interval > 0 {
			// Count the interval from now rather than from epoch 0,
			// otherwise the job would rotate on its next tick.
			err = a.SettingService.SetWarpLastUpdate(time.Now().Unix())
		}
	default:
		unknownAction(c)
		return
	}

	jsonObj(c, resp, err)
}

// nord handles NordVPN-related operations based on the action parameter.
func (a *XraySettingController) nord(c *gin.Context) {
	action := c.Param("action")
	var resp string
	var err error
	switch action {
	case "countries":
		resp, err = a.NordService.GetCountries()
	case "servers":
		countryId := c.PostForm("countryId")
		resp, err = a.NordService.GetServers(countryId)
	case "reg":
		token := c.PostForm("token")
		resp, err = a.NordService.GetCredentials(token)
	case "setKey":
		key := c.PostForm("key")
		resp, err = a.NordService.SetKey(key)
	case "data":
		resp, err = a.NordService.GetNordData()
	case "del":
		err = a.NordService.DelNordData()
	default:
		unknownAction(c)
		return
	}

	jsonObj(c, resp, err)
}

// tor handles the managed Tor sidecar (internal/tor) based on the action parameter.
func (a *XraySettingController) tor(c *gin.Context) {
	action := c.Param("action")
	var resp any
	var err error
	switch action {
	case "status":
		resp = a.TorService.Status()
	case "start":
		err = a.TorService.Start()
	case "stop":
		err = a.TorService.Stop()
	case "install":
		err = a.TorService.Install()
	case "uninstall":
		err = a.TorService.Uninstall()
	case "ip":
		resp, err = a.TorService.CurrentIP()
	case "newIdentity":
		err = a.TorService.NewIdentity()
	default:
		unknownAction(c)
		return
	}
	jsonObj(c, resp, err)
}

// psiphon handles the managed Psiphon sidecar (internal/psiphon) based on the
// action parameter. "region" only restarts; the UI calls "verify" separately.
func (a *XraySettingController) psiphon(c *gin.Context) {
	action := c.Param("action")
	var resp any
	var err error
	switch action {
	case "status":
		resp, err = a.PsiphonService.Status()
	case "start":
		err = a.PsiphonService.Start()
	case "stop":
		err = a.PsiphonService.Stop()
	case "install":
		err = a.PsiphonService.Install()
	case "uninstall":
		err = a.PsiphonService.Uninstall()
	case "region":
		err = a.PsiphonService.SetEgressRegion(c.PostForm("region"))
	case "verify":
		resp, err = a.PsiphonService.CurrentExit()
	default:
		unknownAction(c)
		return
	}
	jsonObj(c, resp, err)
}

// naiveProxy handles the NaiveProxy engine binary (internal/naiveproxy) and its certificates
// by the action parameter. The engine runs per inbound, so there is no start/stop.
func (a *XraySettingController) naiveProxy(c *gin.Context) {
	action := c.Param("action")
	var resp any
	var err error
	switch action {
	case "status":
		resp = a.NaiveProxyService.Status()
	case "install":
		err = a.NaiveProxyService.Install()
	case "certs":
		resp, err = a.NaiveProxyService.Certs()
	case "certRetry":
		var inboundId int
		if inboundId, err = strconv.Atoi(c.PostForm("inboundId")); err == nil {
			err = a.NaiveProxyService.RetryCert(inboundId)
		}
	default:
		unknownAction(c)
		return
	}
	jsonObj(c, resp, err)
}

// psiphonCountries lists the country tunnels (internal/psiphon) with how each stands, and how many there may be.
func (a *XraySettingController) psiphonCountries(c *gin.Context) {
	resp, err := a.PsiphonService.Countries()
	jsonObj(c, resp, err)
}

// psiphonCountry changes the country tunnels: add and remove take a region, start, stop and probe a region or all.
// It answers the list as it stands, also on failure (a country that did not start says why); probe answers measurements.
func (a *XraySettingController) psiphonCountry(c *gin.Context) {
	region := c.PostForm("region")
	var (
		resp any
		err  error
	)
	switch c.Param("action") {
	case "add":
		err = a.PsiphonService.AddCountry(region)
	case "remove":
		err = a.PsiphonService.RemoveCountry(region)
	case "start":
		err = a.PsiphonService.StartCountries(region)
	case "stop":
		err = a.PsiphonService.StopCountries(region)
	case "probe":
		resp, err = a.PsiphonService.ProbeCountries(region)
		jsonObj(c, resp, err)
		return
	default:
		unknownAction(c)
		return
	}
	// The list is read again even when the action failed: a start that failed in one country says why there.
	view, listErr := a.PsiphonService.Countries()
	if err == nil {
		err = listErr
	}
	jsonObj(c, view, err)
}

// psiphonRegions lists the ISO 3166-1 alpha-2 codes the region picker offers, each marked by whether Psiphon has servers there once
// a tunnel has said so. A plain GET: it reads the notices of the tunnels and the last list kept.
func (a *XraySettingController) psiphonRegions(c *gin.Context) {
	jsonObj(c, a.PsiphonService.Regions(), nil)
}

// psiphonScan answers how the scan of the regions stands: the one that runs, or the last one that ran.
func (a *XraySettingController) psiphonScan(c *gin.Context) {
	jsonObj(c, a.PsiphonService.ScanStatus(), nil)
}

// psiphonScanAction starts or cancels the scan (start takes a comma separated list, "all" or none) or switches the weekly one on or
// off (schedule takes weekly=true or false); all answer the status as GET psiphon/scan does, also on failure.
func (a *XraySettingController) psiphonScanAction(c *gin.Context) {
	var err error
	switch c.Param("action") {
	case "start":
		err = a.PsiphonService.ScanRegions(strings.FieldsFunc(c.PostForm("regions"), func(r rune) bool { return r == ',' || r == ' ' }))
	case "cancel":
		a.PsiphonService.CancelScan()
	case "schedule":
		err = a.PsiphonService.SetScanWeekly(c.PostForm("weekly") == "true")
	default:
		unknownAction(c)
		return
	}
	jsonObj(c, a.PsiphonService.ScanStatus(), err)
}

// psiphonConfigUpload replaces the admin-supplied psiphon.config. Multipart
// rather than JSON, following frontProxyDecoyUpload's precedent.
func (a *XraySettingController) psiphonConfigUpload(c *gin.Context) {
	file, _, err := c.Request.FormFile("config")
	if err != nil {
		jsonMsg(c, I18nWeb(c, "pages.settings.toasts.psiphonConfigUpload"), err)
		return
	}
	defer file.Close()
	raw, err := io.ReadAll(io.LimitReader(file, 1<<20))
	if err != nil {
		jsonMsg(c, I18nWeb(c, "pages.settings.toasts.psiphonConfigUpload"), err)
		return
	}
	if err := a.PsiphonService.SaveConfig(raw); err != nil {
		jsonMsg(c, I18nWeb(c, "pages.settings.toasts.psiphonConfigUpload"), err)
		return
	}
	resp, err := a.PsiphonService.Status()
	jsonObj(c, resp, err)
}

// wireproxy handles the managed WARP-via-wireproxy sidecar
// (internal/wireproxy) based on the action parameter. "repair" re-runs the
// admin's own warpwp endpoint scan; mode defaults to its cheapest ("check").
func (a *XraySettingController) wireproxy(c *gin.Context) {
	action := c.Param("action")
	var resp any
	var err error
	switch action {
	case "status":
		resp, err = a.WireproxyService.Status()
	case "start":
		err = a.WireproxyService.Start()
	case "stop":
		err = a.WireproxyService.Stop()
	case "install":
		err = a.WireproxyService.Install()
	case "uninstall":
		err = a.WireproxyService.Uninstall()
	case "repair":
		mode := wireproxy.RepairMode(c.PostForm("mode"))
		if mode == "" {
			mode = wireproxy.RepairCheck
		}
		err = a.WireproxyService.Repair(mode)
	case "fixRouting":
		err = a.WireproxyService.FixRouting()
	default:
		unknownAction(c)
		return
	}
	jsonObj(c, resp, err)
}

// frontProxy handles the built-in reverse proxy (internal/frontproxy) based on
// the action parameter. Port and decoy edits still need a panel restart.
func (a *XraySettingController) frontProxy(c *gin.Context) {
	action := c.Param("action")
	var resp any
	var err error
	switch action {
	case "status":
		resp = a.FrontProxyService.Status()
	case "start":
		err = a.FrontProxyService.Start()
	case "stop":
		err = a.FrontProxyService.Stop()
	case "removeDecoy":
		err = a.FrontProxyService.RemoveDecoy()
	default:
		unknownAction(c)
		return
	}
	jsonObj(c, resp, err)
}

// adGuard handles the AdGuard Home cover story (internal/adguard) based on the
// action parameter. "install" is the one-button path: it downloads, configures,
// starts, and points the reverse proxy's decoy at it.
func (a *XraySettingController) adGuard(c *gin.Context) {
	action := c.Param("action")
	var resp any
	var err error
	switch action {
	case "status":
		resp = a.AdGuardService.Status()
	case "install":
		err = a.AdGuardService.Install()
	case "uninstall":
		err = a.AdGuardService.Uninstall()
	case "start":
		err = a.AdGuardService.Start()
	case "stop":
		err = a.AdGuardService.Stop()
	case "credentials":
		err = a.AdGuardService.SetCredentials(c.PostForm("user"), c.PostForm("password"))
	default:
		unknownAction(c)
		return
	}
	if err != nil {
		jsonMsg(c, I18nWeb(c, "pages.settings.toasts.adGuard"), err)
		return
	}
	if resp == nil {
		resp = a.AdGuardService.Status()
	}
	jsonObj(c, resp, nil)
}

// frontProxyDecoyUpload replaces the reverse proxy's decoy site with an uploaded
// zip. Multipart rather than JSON, following importDB's precedent.
func (a *XraySettingController) frontProxyDecoyUpload(c *gin.Context) {
	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, decoySiteUploadLimit)
	file, header, err := c.Request.FormFile("site")
	if err != nil {
		jsonMsg(c, I18nWeb(c, "pages.settings.toasts.frontProxyDecoyUpload"), err)
		return
	}
	defer file.Close()
	if err := a.FrontProxyService.InstallDecoy(file, header.Size); err != nil {
		jsonMsg(c, I18nWeb(c, "pages.settings.toasts.frontProxyDecoyUpload"), err)
		return
	}
	jsonObj(c, a.FrontProxyService.Status(), nil)
}

// getFrontProxyPathRoutes returns the panel-wide list of path-routed
// XHTTP/WS inbounds -- mirrors InboundController.getFallbacks's shape, one
// list for the whole reverse proxy instead of per master inbound.
func (a *XraySettingController) getFrontProxyPathRoutes(c *gin.Context) {
	rows, err := a.FrontProxyPathService.GetAll()
	if err != nil {
		jsonMsg(c, I18nWeb(c, "get"), err)
		return
	}
	jsonObj(c, rows, nil)
}

// setFrontProxyPathRoutes atomically replaces the path-route list and
// reloads the running reverse proxy (not RestartXray -- this feature never
// touches Xray's own config, only frontproxy's own routing table).
func (a *XraySettingController) setFrontProxyPathRoutes(c *gin.Context) {
	type body struct {
		Routes []service.FrontProxyPathInput `json:"routes"`
	}
	var b body
	if err := c.ShouldBindJSON(&b); err != nil {
		jsonMsg(c, I18nWeb(c, "somethingWentWrong"), err)
		return
	}
	secretPaths, err := service.SecretPaths(&a.SettingService)
	if err != nil {
		jsonMsg(c, I18nWeb(c, "somethingWentWrong"), err)
		return
	}
	if err := a.FrontProxyPathService.SetAll(b.Routes, secretPaths...); err != nil {
		jsonMsg(c, I18nWeb(c, "somethingWentWrong"), err)
		return
	}
	if err := a.FrontProxyService.Reload(); err != nil {
		jsonMsg(c, I18nWeb(c, "somethingWentWrong"), err)
		return
	}
	jsonMsg(c, I18nWeb(c, "pages.settings.toasts.frontProxyPathRoutesSaved"), nil)
}

func (a *XraySettingController) pia(c *gin.Context) {
	action := c.Param("action")
	var resp any
	var err error
	switch action {
	case "countries":
		resp, err = a.PiaService.GetCountries()
	case "servers":
		resp, err = a.PiaService.GetServers(c.PostForm("countryCode"))
	case "reg":
		var req struct {
			Username  string `form:"username" json:"username"`
			Password  string `form:"password" json:"password"`
			AutoRenew bool   `form:"autoRenew" json:"autoRenew"`
		}
		if err = c.ShouldBind(&req); err == nil {
			resp, err = a.PiaService.Login(req.Username, req.Password, req.AutoRenew)
		}
	case "disableRenewal":
		resp, err = a.PiaService.DisableRenewal()
	case "data":
		resp, err = a.PiaService.GetPiaData()
	case "del":
		err = a.PiaService.DelPiaData()
	case "addKey":
		resp, err = a.PiaService.AddKey(c.PostForm("hostname"))
	default:
		unknownAction(c)
		return
	}
	if err != nil {
		var pe *piaprotocol.Error
		if errors.As(err, &pe) && pe != nil {
			jsonObj(c, nil, common.NewError(pe.Message))
			return
		}
		jsonObj(c, nil, err)
		return
	}
	jsonObj(c, resp, nil)
}

// getOutboundsTraffic retrieves the traffic statistics for outbounds.
func (a *XraySettingController) getOutboundsTraffic(c *gin.Context) {
	outboundsTraffic, err := a.OutboundService.GetOutboundsTraffic()
	if err != nil {
		jsonMsg(c, I18nWeb(c, "pages.settings.toasts.getOutboundTrafficError"), err)
		return
	}
	jsonObj(c, outboundsTraffic, nil)
}

// resetOutboundsTraffic resets the traffic statistics for the specified outbound tag.
func (a *XraySettingController) resetOutboundsTraffic(c *gin.Context) {
	tag := c.PostForm("tag")
	err := a.OutboundService.ResetOutboundTraffic(tag)
	if err != nil {
		jsonMsg(c, I18nWeb(c, "pages.settings.toasts.resetOutboundTrafficError"), err)
		return
	}
	jsonObj(c, "", nil)
}

// resolveSpeedTestUrls loads speed-test targets only for mode "speed", piped
// through SanitizePublicHTTPURL like the outbound test URL (SSRF guard).
func (a *XraySettingController) resolveSpeedTestUrls(mode string) (downloadURL string, uploadURL string, err error) {
	if mode != "speed" {
		return "", "", nil
	}
	downloadURL, _ = a.SettingService.GetXraySpeedDownloadUrl()
	downloadURL, err = service.SanitizePublicHTTPURL(downloadURL, false)
	if err != nil {
		return "", "", err
	}
	uploadURL, _ = a.SettingService.GetXraySpeedUploadUrl()
	uploadURL, err = service.SanitizePublicHTTPURL(uploadURL, false)
	if err != nil {
		return "", "", err
	}
	return downloadURL, uploadURL, nil
}

// parseOutboundLink turns one share link into the template outbound it stands for, saving nothing.
// includeProxy=true also reads socks5://, socks5h:// and http:// URLs, which only the outbound form imports.
func (a *XraySettingController) parseOutboundLink(c *gin.Context) {
	c.Header("Cache-Control", "no-store")
	parse := link.ParseLink
	if includeProxy, _ := strconv.ParseBool(c.PostForm("includeProxy")); includeProxy {
		parse = link.ParseOutboundImport
	}
	res, err := parse(c.PostForm("link"))
	if err != nil {
		jsonMsg(c, I18nWeb(c, "pages.xray.outboundForm.linkInvalid"), err)
		return
	}
	jsonObj(c, res.Outbound, nil)
}

// testOutbound tests one outbound. Optional "allOutbounds" resolves
// dialerProxy chains; "mode" is tcp/real/speed/http (default) -- see TestOutbounds.
func (a *XraySettingController) testOutbound(c *gin.Context) {
	outboundJSON := c.PostForm("outbound")
	allOutboundsJSON := c.PostForm("allOutbounds")
	mode := c.PostForm("mode")

	if outboundJSON == "" {
		jsonMsg(c, I18nWeb(c, "somethingWentWrong"), common.NewError("outbound parameter is required"))
		return
	}

	// Load the test URL from server settings to prevent SSRF via user-controlled URLs
	testURL, _ := a.SettingService.GetXrayOutboundTestUrl()
	testURL, err := service.SanitizePublicHTTPURL(testURL, false)
	if err != nil {
		jsonMsg(c, I18nWeb(c, "somethingWentWrong"), err)
		return
	}
	speedDownloadURL, speedUploadURL, err := a.resolveSpeedTestUrls(mode)
	if err != nil {
		jsonMsg(c, I18nWeb(c, "somethingWentWrong"), err)
		return
	}

	result, err := a.OutboundService.TestOutbound(outboundJSON, testURL, allOutboundsJSON, mode, speedDownloadURL, speedUploadURL, a.panelDNS())
	if err != nil {
		jsonMsg(c, I18nWeb(c, "somethingWentWrong"), err)
		return
	}

	jsonObj(c, result, nil)
}

// testOutbounds tests a batch of outbounds (required "outbounds", JSON array)
// through one shared temp xray instance; "mode" is tcp/real/speed/http (default).
func (a *XraySettingController) testOutbounds(c *gin.Context) {
	outboundsJSON := c.PostForm("outbounds")
	allOutboundsJSON := c.PostForm("allOutbounds")
	mode := c.PostForm("mode")

	if outboundsJSON == "" {
		jsonMsg(c, I18nWeb(c, "somethingWentWrong"), common.NewError("outbounds parameter is required"))
		return
	}

	// Load the test URL from server settings to prevent SSRF via user-controlled URLs
	testURL, _ := a.SettingService.GetXrayOutboundTestUrl()
	testURL, err := service.SanitizePublicHTTPURL(testURL, false)
	if err != nil {
		jsonMsg(c, I18nWeb(c, "somethingWentWrong"), err)
		return
	}
	speedDownloadURL, speedUploadURL, err := a.resolveSpeedTestUrls(mode)
	if err != nil {
		jsonMsg(c, I18nWeb(c, "somethingWentWrong"), err)
		return
	}

	results, err := a.OutboundService.TestOutbounds(outboundsJSON, testURL, allOutboundsJSON, mode, speedDownloadURL, speedUploadURL, a.panelDNS())
	if err != nil {
		jsonMsg(c, I18nWeb(c, "somethingWentWrong"), err)
		return
	}

	jsonObj(c, results, nil)
}

// panelDNS is the stored template's dns section; the outbound test resolves with it, as the
// running core does, or a name only the panel's resolvers know fails the test (#7131).
func (a *XraySettingController) panelDNS() json_util.RawMessage {
	template, err := a.SettingService.GetXrayConfigTemplate()
	if err != nil {
		return nil
	}
	var cfg struct {
		DNS json_util.RawMessage `json:"dns"`
	}
	if json.Unmarshal([]byte(template), &cfg) != nil {
		return nil
	}
	return cfg.DNS
}

// balancerStatus reports the live state (override + strategy picks) of the
// balancer tags given as a comma-separated "tags" form field.
func (a *XraySettingController) balancerStatus(c *gin.Context) {
	raw := c.PostForm("tags")
	var tags []string
	for tag := range strings.SplitSeq(raw, ",") {
		if tag = strings.TrimSpace(tag); tag != "" {
			tags = append(tags, tag)
		}
	}
	statuses, err := a.XrayService.GetBalancersStatus(tags)
	if err != nil {
		jsonMsg(c, I18nWeb(c, "somethingWentWrong"), err)
		return
	}
	byTag := make(map[string]service.BalancerStatus, len(statuses))
	for _, status := range statuses {
		byTag[status.Tag] = status
	}
	jsonObj(c, byTag, nil)
}

// balancerOverride forces a balancer to a specific outbound tag; an empty
// "target" clears the override.
func (a *XraySettingController) balancerOverride(c *gin.Context) {
	tag := c.PostForm("tag")
	if tag == "" {
		jsonMsg(c, I18nWeb(c, "somethingWentWrong"), common.NewError("tag is required"))
		return
	}
	target := c.PostForm("target")
	if err := a.XrayService.OverrideBalancer(tag, target); err != nil {
		jsonMsg(c, I18nWeb(c, "somethingWentWrong"), err)
		return
	}
	jsonObj(c, "", nil)
}

// routeTest asks the running core which outbound it would route a synthetic
// connection to.
func (a *XraySettingController) routeTest(c *gin.Context) {
	port := 0
	if portStr := c.PostForm("port"); portStr != "" {
		parsed, err := strconv.Atoi(portStr)
		if err != nil || parsed < 0 || parsed > 65535 {
			jsonMsg(c, I18nWeb(c, "somethingWentWrong"), common.NewError("invalid port"))
			return
		}
		port = parsed
	}
	req := xray.RouteTestRequest{
		InboundTag: c.PostForm("inboundTag"),
		Domain:     c.PostForm("domain"),
		IP:         c.PostForm("ip"),
		Port:       port,
		Network:    c.PostForm("network"),
		Protocol:   c.PostForm("protocol"),
		Email:      c.PostForm("email"),
	}
	if req.Domain == "" && req.IP == "" {
		jsonMsg(c, I18nWeb(c, "somethingWentWrong"), common.NewError("domain or ip is required"))
		return
	}
	result, err := a.XrayService.TestRoute(req)
	if err != nil {
		jsonMsg(c, I18nWeb(c, "somethingWentWrong"), err)
		return
	}
	jsonObj(c, result, nil)
}

// maxGeodataTokens bounds one validation request; a routing rule listing more
// categories than this is not something the panel needs to answer for.
const maxGeodataTokens = 500

// geodataFiles lists the geo databases Xray resolves geosite:/geoip: tokens
// against, including ones that failed to parse.
func (a *XraySettingController) geodataFiles(c *gin.Context) {
	files, err := a.GeodataService.Files()
	if err != nil {
		jsonMsg(c, I18nWeb(c, "somethingWentWrong"), err)
		return
	}
	jsonObj(c, files, nil)
}

// geodataCategories returns one page of a database's categories.
func (a *XraySettingController) geodataCategories(c *gin.Context) {
	offset, limit := geodataPaging(c)
	page, err := a.GeodataService.Categories(c.Query("file"), c.Query("q"), offset, limit)
	if err != nil {
		jsonMsg(c, I18nWeb(c, "somethingWentWrong"), err)
		return
	}
	jsonObj(c, page, nil)
}

// geodataEntries returns one page of the domains or CIDRs inside a category.
func (a *XraySettingController) geodataEntries(c *gin.Context) {
	code := c.Query("code")
	if code == "" {
		jsonMsg(c, I18nWeb(c, "somethingWentWrong"), common.NewError("code is required"))
		return
	}
	offset, limit := geodataPaging(c)
	page, err := a.GeodataService.Entries(c.Query("file"), code, c.Query("q"), offset, limit)
	if err != nil {
		jsonMsg(c, I18nWeb(c, "somethingWentWrong"), err)
		return
	}
	jsonObj(c, page, nil)
}

// geodataValidate reports which routing tokens do not resolve against the
// databases on disk.
func (a *XraySettingController) geodataValidate(c *gin.Context) {
	// Split with a bound rather than splitting first: a 10 MB body of commas
	// would otherwise allocate millions of strings before the limit is checked.
	tokens := strings.SplitN(c.PostForm("tokens"), ",", maxGeodataTokens+1)
	if len(tokens) > maxGeodataTokens {
		jsonMsg(c, I18nWeb(c, "somethingWentWrong"), common.NewErrorf("too many tokens: over %d", maxGeodataTokens))
		return
	}
	jsonObj(c, a.GeodataService.Validate(c.PostForm("kind") == "ip", tokens), nil)
}

func geodataPaging(c *gin.Context) (int, int) {
	offset, err := strconv.Atoi(c.Query("offset"))
	if err != nil {
		offset = 0
	}
	limit, err := strconv.Atoi(c.Query("limit"))
	if err != nil {
		limit = 0
	}
	return offset, limit
}

// --- Outbound Subscription handlers ---

func (a *XraySettingController) listOutboundSubs(c *gin.Context) {
	list, err := a.OutboundSubscriptionService.List()
	if err != nil {
		jsonMsg(c, "Failed to list outbound subscriptions", err)
		return
	}
	jsonObj(c, list, nil)
}

func (a *XraySettingController) createOutboundSub(c *gin.Context) {
	remark := c.PostForm("remark")
	rawURL := c.PostForm("url")
	prefix := c.PostForm("tagPrefix")
	userAgent := c.PostForm("userAgent")
	enabled := c.PostForm("enabled") != "false"
	allowPrivate := c.PostForm("allowPrivate") == "true"
	allowInsecure := c.PostForm("allowInsecure") == "true"
	prepend := c.PostForm("prepend") == "true"
	intervalStr := c.PostForm("updateInterval")
	interval := 600
	if intervalStr != "" {
		if v, err := parseIntSafe(intervalStr); err == nil && v > 0 {
			interval = v
		}
	}
	sub, err := a.OutboundSubscriptionService.Create(remark, rawURL, prefix, userAgent, enabled, interval, allowPrivate, prepend, allowInsecure)
	if err != nil {
		jsonMsg(c, "Failed to create outbound subscription", err)
		return
	}
	jsonObj(c, sub, nil)
}

func (a *XraySettingController) updateOutboundSub(c *gin.Context) {
	id := c.Param("id")
	var subID int
	if _, err := fmt.Sscanf(id, "%d", &subID); err != nil {
		jsonMsg(c, "Invalid id", err)
		return
	}
	remark := c.PostForm("remark")
	rawURL := c.PostForm("url")
	prefix := c.PostForm("tagPrefix")
	userAgent := c.PostForm("userAgent")
	enabled := c.PostForm("enabled") != "false"
	allowPrivate := c.PostForm("allowPrivate") == "true"
	allowInsecure := c.PostForm("allowInsecure") == "true"
	prepend := c.PostForm("prepend") == "true"
	intervalStr := c.PostForm("updateInterval")
	interval := 600
	if intervalStr != "" {
		if v, err := parseIntSafe(intervalStr); err == nil && v > 0 {
			interval = v
		}
	}
	if err := a.OutboundSubscriptionService.Update(subID, remark, rawURL, prefix, userAgent, enabled, interval, allowPrivate, prepend, allowInsecure); err != nil {
		jsonMsg(c, "Failed to update outbound subscription", err)
		return
	}
	// enabled and prepend decide which outbounds are merged and where.
	a.XrayService.SetToNeedRestart()
	jsonObj(c, "", nil)
}

func (a *XraySettingController) deleteOutboundSub(c *gin.Context) {
	id := c.Param("id")
	var subID int
	if _, err := fmt.Sscanf(id, "%d", &subID); err != nil {
		jsonMsg(c, "Invalid id", err)
		return
	}
	if err := a.OutboundSubscriptionService.Delete(subID); err != nil {
		jsonMsg(c, "Failed to delete outbound subscription", err)
		return
	}
	// Signal that xray should drop this subscription's outbounds on next reload.
	a.XrayService.SetToNeedRestart()
	jsonObj(c, "", nil)
}

func (a *XraySettingController) refreshOutboundSub(c *gin.Context) {
	id := c.Param("id")
	var subID int
	if _, err := fmt.Sscanf(id, "%d", &subID); err != nil {
		jsonMsg(c, "Invalid id", err)
		return
	}
	obs, err := a.OutboundSubscriptionService.Refresh(subID)
	if err != nil {
		jsonMsg(c, "Refresh failed", err)
		return
	}
	// Signal that xray should pick up the new outbounds on next restart/reload
	a.XrayService.SetToNeedRestart()
	jsonObj(c, obs, nil)
}

func (a *XraySettingController) moveOutboundSub(c *gin.Context) {
	id := c.Param("id")
	var subID int
	if _, err := fmt.Sscanf(id, "%d", &subID); err != nil {
		jsonMsg(c, "Invalid id", err)
		return
	}
	up := c.PostForm("dir") == "up"
	if err := a.OutboundSubscriptionService.Move(subID, up); err != nil {
		jsonMsg(c, "Failed to reorder outbound subscription", err)
		return
	}
	// Order affects the merged outbounds, so xray needs a reload.
	a.XrayService.SetToNeedRestart()
	jsonObj(c, "", nil)
}

// parseOutboundSubURL is a preview endpoint: it fetches + parses the provided
// URL but does not persist anything. Useful for the "add subscription" flow
// so the user can see the resulting outbounds (and assigned tags) before saving.
func (a *XraySettingController) parseOutboundSubURL(c *gin.Context) {
	rawURL := c.PostForm("url")
	if rawURL == "" {
		jsonMsg(c, "url is required", common.NewError("missing url"))
		return
	}
	allowPrivate := c.PostForm("allowPrivate") == "true"
	allowInsecure := c.PostForm("allowInsecure") == "true"
	userAgent := c.PostForm("userAgent")
	obs, err := a.OutboundSubscriptionService.Preview(rawURL, userAgent, allowPrivate, allowInsecure)
	if err != nil {
		jsonMsg(c, "Failed to fetch/parse subscription", err)
		return
	}
	jsonObj(c, obs, nil)
}

func parseIntSafe(s string) (int, error) {
	var v int
	_, err := fmt.Sscanf(s, "%d", &v)
	return v, err
}

// sharedRoutingBodyLimit leaves room for the JSON around the 256 KiB rule list.
const sharedRoutingBodyLimit = 512 << 10

// listMasterRouting shows this panel's admin the rules master panels sent to it.
func (a *XraySettingController) listMasterRouting(c *gin.Context) {
	rows, err := a.MasterRoutingService.List()
	if err != nil {
		jsonMsg(c, I18nWeb(c, "get"), err)
		return
	}
	jsonObj(c, rows, nil)
}

// acceptMasterRouting takes the rules a master wants this panel to run. A refusal is
// answered with the bare reason: the master shows it next to this node.
func (a *XraySettingController) acceptMasterRouting(c *gin.Context) {
	var req struct {
		MasterGuid string          `json:"masterGuid"`
		Rules      json.RawMessage `json:"rules"`
	}
	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, sharedRoutingBodyLimit)
	if err := c.ShouldBindJSON(&req); err != nil {
		pureJsonMsg(c, http.StatusOK, false, "invalid routing request: "+err.Error())
		return
	}
	hash, err := a.MasterRoutingService.AcceptContext(c.Request.Context(), req.MasterGuid, req.Rules)
	if err != nil {
		logger.Warningf("routing rules from master %q refused: %v", req.MasterGuid, err)
		pureJsonMsg(c, http.StatusOK, false, err.Error())
		return
	}
	jsonObj(c, service.MasterRoutingAck{Hash: hash}, nil)
}

// removeMasterRouting lets this panel's own admin drop one master's rules.
func (a *XraySettingController) removeMasterRouting(c *gin.Context) {
	var req struct {
		MasterGuid string `json:"masterGuid" form:"masterGuid"`
	}
	if err := c.ShouldBind(&req); err != nil {
		jsonMsg(c, I18nWeb(c, "pages.xray.masterRouting.removed"), err)
		return
	}
	jsonMsg(c, I18nWeb(c, "pages.xray.masterRouting.removed"), a.MasterRoutingService.Remove(req.MasterGuid))
}
