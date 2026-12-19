// Package settings 是设置模块：对话模型、本地模型与镜像、个性化三页。
//
// 模块自包含「模型 + 视图」：Model 持有自己的信号与后台刷新入口，View 只读 Model。
// 它不持有其它模块的引用：本地服务就绪信号由组装方注入，模型名信号由 app 读走给对话模块。
package settings

import (
	"context"
	"errors"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"

	"ark/internal/imagegen"
	"ark/internal/llm"
	"ark/internal/personal"
	"ark/internal/service"
	"ark/internal/sidecar"
)

const (
	fullRefreshInterval = time.Second
	jobRefreshInterval  = 200 * time.Millisecond
)

// Model 是设置模块的状态。app 持有它并把 View 接到路由上。
type Model struct {
	settings *service.SettingsService
	local    *service.LocalModelService
	personal *personal.Store

	// Sidecar 是本地服务是否就绪的共享信号：本模块与导入模块都会写它，由组装方创建后注入。
	Sidecar *ui.Signal[bool]

	Provider *ui.Signal[string]
	APIKey   *ui.Signal[string]
	BaseURL  *ui.Signal[string]
	Model    *ui.Signal[string]
	Status   *ui.Signal[string]
	Tab      *ui.Signal[int] // 0 对话模型，1 本地模型，2 个性化，3 图像生成

	ImageProvider *ui.Signal[string]
	ImageAPIKey   *ui.Signal[string]
	ImageBaseURL  *ui.Signal[string]
	ImageModel    *ui.Signal[string]
	ImageStatus   *ui.Signal[string]
	Identity      *ui.Signal[string]
	Soul          *ui.Signal[string]
	User          *ui.Signal[string]
	Memory        *ui.Signal[string]
	PersonalMsg   *ui.Signal[string]

	LocalModels   *ui.Signal[[]service.LocalModelView]
	ServiceState  *ui.Signal[sidecar.State]
	ServiceError  *ui.Signal[string]
	MemoryStats   *ui.Signal[sidecar.MemoryStats]
	DownloadJobs  *ui.Signal[map[string]service.LocalDownloadJob]
	EndpointMode  *ui.Signal[string]
	EndpointValue *ui.Signal[string]
	EndpointMsg   *ui.Signal[string]
}

// NewModel 创建设置模块。settings、local 与 ps 都可以为 nil：没有服务时对应设置不落库，
// 没有个人目录时个性化页不可用。sidecar 是 app 持有的共享就绪信号。
func NewModel(settings *service.SettingsService, local *service.LocalModelService, ps *personal.Store, sidecarReady *ui.Signal[bool]) *Model {
	ctx := context.Background()
	hfEndpoint := ""
	defaults := llm.NewRegistry().Default()
	provider, apiKey, baseURL, model := string(defaults.ID), "", defaults.DefaultBaseURL, defaults.DefaultModel
	imageDefaults := imagegen.DefaultConfig()
	imageProvider, imageAPIKey, imageBaseURL, imageModel := imageDefaults.Provider, "", imageDefaults.BaseURL, imageDefaults.Model
	if settings != nil {
		hfEndpoint, _ = settings.HFEndpoint(ctx)
		for key, dst := range map[string]*string{
			llm.SettingProvider:      &provider,
			llm.SettingAPIKey:        &apiKey,
			llm.SettingBaseURL:       &baseURL,
			llm.SettingModel:         &model,
			imagegen.SettingProvider: &imageProvider,
			imagegen.SettingAPIKey:   &imageAPIKey,
			imagegen.SettingBaseURL:  &imageBaseURL,
			imagegen.SettingModel:    &imageModel,
		} {
			if v, err := settings.GetSetting(ctx, key); err == nil && v != "" {
				*dst = v
			}
		}
	}
	localModels := []service.LocalModelView(nil)
	localState := sidecar.StateStopped
	var localServiceErr error
	localJobs := map[string]service.LocalDownloadJob{}
	if local != nil {
		localModels, _ = local.ListLocalModels(ctx)
		localState, localServiceErr = local.LocalServiceStatus()
		localJobs = local.LocalDownloadJobs()
	}
	localErrText := ""
	if localServiceErr != nil {
		localErrText = localServiceErr.Error()
	}
	return &Model{
		settings:      settings,
		local:         local,
		personal:      ps,
		Sidecar:       sidecarReady,
		Provider:      ui.NewSignal(provider),
		APIKey:        ui.NewSignal(apiKey),
		BaseURL:       ui.NewSignal(baseURL),
		Model:         ui.NewSignal(model),
		Status:        ui.NewSignal(""),
		Tab:           ui.NewSignal(0),
		ImageProvider: ui.NewSignal(imageProvider),
		ImageAPIKey:   ui.NewSignal(imageAPIKey),
		ImageBaseURL:  ui.NewSignal(imageBaseURL),
		ImageModel:    ui.NewSignal(imageModel),
		ImageStatus:   ui.NewSignal(""),
		Identity:      ui.NewSignal(""),
		Soul:          ui.NewSignal(""),
		User:          ui.NewSignal(""),
		Memory:        ui.NewSignal(""),
		PersonalMsg:   ui.NewSignal(""),
		LocalModels:   ui.NewSignalFunc(localModels, sameLocalModels),
		ServiceState:  ui.NewSignal(localState),
		ServiceError:  ui.NewSignal(localErrText),
		MemoryStats:   ui.NewSignal(sidecar.MemoryStats{}),
		DownloadJobs:  ui.NewSignalFunc(localJobs, sameLocalDownloadJobs),

		EndpointMode:  ui.NewSignal(endpointMode(hfEndpoint)),
		EndpointValue: ui.NewSignal(endpointCustomValue(hfEndpoint)),
		EndpointMsg:   ui.NewSignal(""),
	}
}

// startRefresh 启动本地模型与服务状态的轮询；视图构建时调用一次。
func (m *Model) startRefresh() {
	c := ui.Current()
	stop := make(chan struct{})
	ui.OnCleanup(func() { close(stop) })

	refreshAll := func() {
		if m.local == nil {
			return
		}
		ctx := context.Background()
		models, _ := m.local.ListLocalModels(ctx)
		m.local.RefreshLocalDownloadJobs(ctx)
		jobs := m.local.LocalDownloadJobs()
		state, serviceErr := m.local.LocalServiceStatus()
		memory, _ := m.local.SidecarMemory(ctx)
		errText := ""
		if serviceErr != nil {
			errText = serviceErr.Error()
		}
		c.Post(func() {
			m.LocalModels.Set(models)
			m.DownloadJobs.Set(jobs)
			m.ServiceState.Set(state)
			m.Sidecar.Set(state == sidecar.StateReady)
			m.ServiceError.Set(errText)
			m.MemoryStats.Set(memory)
		})
	}
	refreshJobs := func() {
		if m.local == nil {
			return
		}
		hasActive := false
		for _, job := range m.local.LocalDownloadJobs() {
			if job.Status == "downloading" {
				hasActive = true
				break
			}
		}
		if !hasActive {
			return
		}
		ctx := context.Background()
		m.local.RefreshLocalDownloadJobs(ctx)
		jobs := m.local.LocalDownloadJobs()
		c.Post(func() { m.DownloadJobs.Set(jobs) })
	}

	go func() {
		refreshAll()
		fullTicker := time.NewTicker(fullRefreshInterval)
		jobTicker := time.NewTicker(jobRefreshInterval)
		defer fullTicker.Stop()
		defer jobTicker.Stop()
		for {
			select {
			case <-stop:
				return
			case <-fullTicker.C:
				refreshAll()
			case <-jobTicker.C:
				refreshJobs()
			}
		}
	}()
}

// saveConversation 把对话模型的连接信息写入本机设置。
func (m *Model) saveConversation() {
	if m.settings == nil {
		m.Status.Set("未接入服务，设置未保存")
		return
	}
	c := ui.Current()
	values := []struct{ key, value string }{
		{llm.SettingProvider, m.Provider.Peek()},
		{llm.SettingModel, m.Model.Peek()},
		{llm.SettingBaseURL, m.BaseURL.Peek()},
		{llm.SettingAPIKey, m.APIKey.Peek()},
	}
	go func() {
		status := "已保存到本机设置"
		for _, kv := range values {
			if err := m.settings.SetSetting(context.Background(), kv.key, kv.value); err != nil {
				status = "保存失败：" + err.Error()
				break
			}
		}
		c.Post(func() { m.Status.Set(status) })
	}()
}

// saveImage 把图像生成后端的连接信息写入本机设置。
func (m *Model) saveImage() {
	if m.settings == nil {
		m.ImageStatus.Set("未接入服务，设置未保存")
		return
	}
	c := ui.Current()
	values := []struct{ key, value string }{
		{imagegen.SettingProvider, m.ImageProvider.Peek()},
		{imagegen.SettingModel, m.ImageModel.Peek()},
		{imagegen.SettingBaseURL, m.ImageBaseURL.Peek()},
		{imagegen.SettingAPIKey, m.ImageAPIKey.Peek()},
	}
	go func() {
		status := "已保存到本机设置"
		for _, kv := range values {
			if err := m.settings.SetSetting(context.Background(), kv.key, kv.value); err != nil {
				status = "保存失败：" + err.Error()
				break
			}
		}
		c.Post(func() { m.ImageStatus.Set(status) })
	}()
}

// saveEndpoint 保存模型下载镜像设置。
func (m *Model) saveEndpoint() {
	c := ui.Current()
	endpoint, err := endpointFromMode(m.EndpointMode.Peek(), m.EndpointValue.Peek())
	if err != nil {
		m.EndpointMsg.Set(err.Error())
		return
	}
	if m.settings == nil {
		m.EndpointMsg.Set("未接入服务，设置未保存")
		return
	}
	status := "已保存；下次启动生效"
	if m.ServiceState.Peek() == sidecar.StateReady {
		status = "已保存；重启本地服务后生效"
	}
	go func() {
		if err := m.settings.SetHFEndpoint(context.Background(), endpoint); err != nil {
			c.Post(func() { m.EndpointMsg.Set("保存失败：" + err.Error()) })
			return
		}
		c.Post(func() { m.EndpointMsg.Set(status) })
	}()
}

func (m *Model) runAction(success string, action func(context.Context) error) {
	c := ui.Current()
	if m.local == nil {
		m.Status.Set("未接入服务，操作未执行")
		return
	}
	go func() {
		err := action(context.Background())
		status := success
		if err != nil {
			status = success + "失败：" + err.Error()
		}
		ctx := context.Background()
		models, _ := m.local.ListLocalModels(ctx)
		m.local.RefreshLocalDownloadJobs(ctx)
		jobs := m.local.LocalDownloadJobs()
		state, serviceErr := m.local.LocalServiceStatus()
		memory, _ := m.local.SidecarMemory(ctx)
		errText := ""
		if serviceErr != nil {
			errText = serviceErr.Error()
		}
		c.Post(func() {
			m.Status.Set(status)
			m.LocalModels.Set(models)
			m.DownloadJobs.Set(jobs)
			m.ServiceState.Set(state)
			m.Sidecar.Set(state == sidecar.StateReady)
			m.ServiceError.Set(errText)
			m.MemoryStats.Set(memory)
		})
	}()
}

func (m *Model) runLocalModel(model service.LocalModelView) {
	m.runAction("模型已运行："+model.Label, func(ctx context.Context) error {
		return m.local.LoadLocalModel(ctx, model.ID)
	})
}

func (m *Model) downloadLocalModel(model service.LocalModelView) {
	c := ui.Current()
	if m.local == nil {
		m.Status.Set("未接入服务，下载未开始")
		return
	}
	go func() {
		jobID, err := m.local.DownloadLocalModel(context.Background(), model.ID)
		status := "已开始下载：" + model.Label
		if err != nil {
			status = "下载失败：" + err.Error()
		} else {
			status += "（" + jobID + "）"
		}
		jobs := m.local.LocalDownloadJobs()
		c.Post(func() {
			m.Status.Set(status)
			m.DownloadJobs.Set(jobs)
		})
	}()
}

func (m *Model) cancelLocalDownload(model service.LocalModelView) {
	job, ok := downloadJobForModel(m.DownloadJobs.Peek(), model.ID)
	if !ok || job.Status != "downloading" {
		return
	}
	m.runAction("已取消下载："+model.Label, func(ctx context.Context) error {
		return m.local.CancelLocalDownload(ctx, job.JobID)
	})
}

// loadPersonal 在后台读取个性化文件，写回主线程的信号。
func (m *Model) loadPersonal(c *ui.Context) {
	if m.personal == nil {
		return
	}
	fields := []struct {
		file personal.File
		sig  *ui.Signal[string]
	}{
		{personal.Identity, m.Identity},
		{personal.Soul, m.Soul},
		{personal.User, m.User},
		{personal.Memory, m.Memory},
	}
	type loadedValue struct {
		sig     *ui.Signal[string]
		content string
	}
	values := make([]loadedValue, 0, len(fields))
	var readErr error
	for _, f := range fields {
		content, err := m.personal.Read(f.file)
		if err != nil {
			readErr = err
			break
		}
		values = append(values, loadedValue{sig: f.sig, content: content})
	}
	c.Post(func() {
		if readErr != nil {
			m.PersonalMsg.Set("读取失败：" + readErr.Error())
			return
		}
		for _, value := range values {
			value.sig.Set(value.content)
		}
		m.PersonalMsg.Set("")
	})
}

// savePersonal 把一个个性化文件写回磁盘。
func (m *Model) savePersonal(c *ui.Context, file personal.File, value *ui.Signal[string], name string) {
	if m.personal == nil {
		m.PersonalMsg.Set("个性化目录未接入，设置未保存")
		return
	}
	content := value.Peek()
	go func() {
		saveErr := m.personal.Write(file, content)
		c.Post(func() {
			if saveErr != nil {
				m.PersonalMsg.Set("保存失败：" + saveErr.Error())
				return
			}
			m.PersonalMsg.Set(name + "已保存，下一轮对话生效")
		})
	}()
}

// ---------- 镜像选项 ----------

const (
	modeDefault = "默认（直连 HF）"
	modeMirror  = "国内镜像（hf-mirror.com）"
	modeCustom  = "自定义"
)

var endpointModes = []string{modeDefault, modeMirror, modeCustom}

func endpointMode(endpoint string) string {
	switch endpoint {
	case "":
		return modeDefault
	case service.HFEndpointMirror:
		return modeMirror
	default:
		return modeCustom
	}
}

func endpointCustomValue(endpoint string) string {
	if endpointMode(endpoint) == modeCustom {
		return endpoint
	}
	return ""
}

func endpointFromMode(mode, custom string) (string, error) {
	switch mode {
	case modeDefault:
		return "", nil
	case modeMirror:
		return service.HFEndpointMirror, nil
	case modeCustom:
		value := strings.TrimSpace(custom)
		if value == "" {
			return "", errors.New("请填写自定义镜像地址")
		}
		return value, nil
	default:
		return "", errors.New("未知的镜像选项")
	}
}

// ---------- 本地模型读数 ----------

func localModelRunning(m service.LocalModelView) bool {
	return m.Loaded || m.RuntimeStatus == "loaded" || m.RuntimeStatus == "active"
}

func downloadJobForModel(jobs map[string]service.LocalDownloadJob, modelID string) (service.LocalDownloadJob, bool) {
	var best service.LocalDownloadJob
	found := false
	for _, job := range jobs {
		if job.ModelID != modelID {
			continue
		}
		if !found || downloadJobPriority(job.Status) > downloadJobPriority(best.Status) {
			best = job
			found = true
		}
	}
	return best, found
}

func downloadJobPriority(status string) int {
	switch status {
	case "downloading":
		return 5
	case service.DownloadInterrupted:
		return 4
	case "download_failed":
		return 3
	case service.DownloadCancelled:
		return 2
	case "downloaded":
		return 1
	default:
		return 0
	}
}

func downloadProgressValue(jobs map[string]service.LocalDownloadJob, modelID string) float64 {
	job, ok := downloadJobForModel(jobs, modelID)
	if !ok || job.Status != "downloading" || job.TotalBytes <= 0 {
		return -1
	}
	value := float64(job.Progress) / 100
	if value < 0 {
		return 0
	}
	if value > 1 {
		return 1
	}
	return value
}

func sameLocalModels(a, b []service.LocalModelView) bool { return slices.Equal(a, b) }

func sameLocalDownloadJobs(a, b map[string]service.LocalDownloadJob) bool { return maps.Equal(a, b) }
