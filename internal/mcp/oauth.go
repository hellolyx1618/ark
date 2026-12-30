package mcp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/modelcontextprotocol/go-sdk/auth"
	"github.com/modelcontextprotocol/go-sdk/oauthex"
	"golang.org/x/oauth2"
)

// errAuthRequired 表示需要用户通过浏览器完成一次交互式授权；
// 自动连接时遇到该错误不会弹窗，而是把 server 标记为 StatusNeedsAuth。
var errAuthRequired = errors.New("ark/mcp: 需要用户授权")

// oauthRecord 是一个 MCP server 的持久化 OAuth 凭据。
// 它只保存在 ~/.myark/mcp-oauth.json（0600），不写进 mcp.json。
type oauthRecord struct {
	AccessToken  string    `json:"access_token,omitempty"`
	TokenType    string    `json:"token_type,omitempty"`
	RefreshToken string    `json:"refresh_token,omitempty"`
	ExpiresAt    time.Time `json:"expires_at,omitempty"`
	ClientID     string    `json:"client_id,omitempty"`
	ClientSecret string    `json:"client_secret,omitempty"`
	TokenURL     string    `json:"token_url,omitempty"`
}

func (r oauthRecord) token() *oauth2.Token {
	if r.AccessToken == "" {
		return nil
	}
	return &oauth2.Token{
		AccessToken:  r.AccessToken,
		TokenType:    r.TokenType,
		RefreshToken: r.RefreshToken,
		Expiry:       r.ExpiresAt,
	}
}

func recordFromToken(tok *oauth2.Token, cfg *oauth2.Config, prev oauthRecord) oauthRecord {
	if tok == nil {
		return prev
	}
	rec := prev
	rec.AccessToken = tok.AccessToken
	if tok.TokenType != "" {
		rec.TokenType = tok.TokenType
	}
	if tok.RefreshToken != "" {
		rec.RefreshToken = tok.RefreshToken
	}
	rec.ExpiresAt = tok.Expiry
	if cfg != nil {
		if cfg.ClientID != "" {
			rec.ClientID = cfg.ClientID
		}
		if cfg.ClientSecret != "" {
			rec.ClientSecret = cfg.ClientSecret
		}
		if cfg.Endpoint.TokenURL != "" {
			rec.TokenURL = cfg.Endpoint.TokenURL
		}
	}
	return rec
}

type oauthStore struct {
	path    string
	mu      sync.Mutex
	records map[string]oauthRecord
}

func loadOAuthStore(path string) (*oauthStore, error) {
	s := &oauthStore{path: path, records: map[string]oauthRecord{}}
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return s, nil
	}
	if err != nil {
		return nil, fmt.Errorf("ark/mcp: 读取 OAuth 凭据：%w", err)
	}
	if len(data) == 0 {
		return s, nil
	}
	if err := json.Unmarshal(data, &s.records); err != nil {
		return nil, fmt.Errorf("ark/mcp: 解析 OAuth 凭据：%w", err)
	}
	if s.records == nil {
		s.records = map[string]oauthRecord{}
	}
	return s, nil
}

func (s *oauthStore) get(id string) (oauthRecord, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	rec, ok := s.records[id]
	return rec, ok
}

func (s *oauthStore) put(id string, rec oauthRecord) error {
	if s == nil {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	prev := s.records[id]
	if rec.RefreshToken == "" {
		rec.RefreshToken = prev.RefreshToken
	}
	if rec.ClientID == "" {
		rec.ClientID = prev.ClientID
	}
	if rec.ClientSecret == "" {
		rec.ClientSecret = prev.ClientSecret
	}
	if rec.TokenURL == "" {
		rec.TokenURL = prev.TokenURL
	}
	if rec.TokenType == "" {
		rec.TokenType = prev.TokenType
	}
	next := make(map[string]oauthRecord, len(s.records)+1)
	for k, v := range s.records {
		next[k] = v
	}
	next[id] = rec
	body, err := json.MarshalIndent(next, "", "  ")
	if err != nil {
		return err
	}
	body = append(body, '\n')
	if err := writePrivateFile(s.path, body); err != nil {
		return fmt.Errorf("ark/mcp: 保存 OAuth 凭据：%w", err)
	}
	s.records = next
	return nil
}

func (s *oauthStore) delete(id string) error {
	if s == nil {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, ok := s.records[id]; !ok {
		return nil
	}
	next := make(map[string]oauthRecord, len(s.records))
	for k, v := range s.records {
		if k != id {
			next[k] = v
		}
	}
	body, err := json.MarshalIndent(next, "", "  ")
	if err != nil {
		return err
	}
	body = append(body, '\n')
	if err := writePrivateFile(s.path, body); err != nil {
		return fmt.Errorf("ark/mcp: 更新 OAuth 凭据：%w", err)
	}
	s.records = next
	return nil
}

func writePrivateFile(path string, body []byte) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, "mcp-oauth-*.json")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpName)
		}
	}()
	if err := tmp.Chmod(0o600); err != nil {
		_ = tmp.Close()
		return err
	}
	if _, err := tmp.Write(body); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmpName, path); err != nil {
		return err
	}
	cleanup = false
	return nil
}

// savingTokenSource 在 oauth2 刷新 access token 后把新 token 写回本地。
type savingTokenSource struct {
	base  oauth2.TokenSource
	store *oauthStore
	id    string
}

func (s *savingTokenSource) Token() (*oauth2.Token, error) {
	tok, err := s.base.Token()
	if err != nil {
		return nil, err
	}
	rec, ok := s.store.get(s.id)
	if !ok {
		rec = oauthRecord{}
	}
	if err := s.store.put(s.id, recordFromToken(tok, nil, rec)); err != nil {
		return nil, err
	}
	return tok, nil
}

type callbackResult struct {
	code    string
	state   string
	iss     string
	errCode string
	errDesc string
}

type fixedCallback struct {
	listener net.Listener
	server   *http.Server
}

// OAuthBroker 管理 MCP OAuth 的本地 loopback 回调、交互式授权窗口与凭据存储。
// 默认使用 DCR + 127.0.0.1 随机端口；配置了 client_id 的服务使用预注册 OAuth + 固定回调。
type OAuthBroker struct {
	store       *oauthStore
	openBrowser func(string) error

	mu          sync.Mutex
	listener    net.Listener
	server      *http.Server
	redirectURL string
	fixed       map[string]*fixedCallback
	interactive map[string]context.Context

	// authMu 保证同一时刻只有一个浏览器授权流程，避免共享回调串台。
	authMu  sync.Mutex
	results chan callbackResult
}

// NewOAuthBroker 从 path 加载凭据；openBrowser 由组装方注入，避免本包依赖 UI。
func NewOAuthBroker(path string, openBrowser func(string) error) (*OAuthBroker, error) {
	store, err := loadOAuthStore(path)
	if err != nil {
		return nil, err
	}
	return &OAuthBroker{
		store:       store,
		openBrowser: openBrowser,
		fixed:       map[string]*fixedCallback{},
		interactive: map[string]context.Context{},
		results:     make(chan callbackResult, 4),
	}, nil
}

// Close 停止本地回调服务。
func (b *OAuthBroker) Close() error {
	if b == nil {
		return nil
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	var firstErr error
	if b.server != nil {
		firstErr = b.server.Close()
		b.server = nil
		b.listener = nil
		b.redirectURL = ""
	}
	for uri, cb := range b.fixed {
		if err := cb.server.Close(); err != nil && firstErr == nil {
			firstErr = err
		}
		delete(b.fixed, uri)
	}
	return firstErr
}

func (b *OAuthBroker) redirectURI() (string, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.redirectURL != "" {
		return b.redirectURL, nil
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return "", fmt.Errorf("ark/mcp: 启动 OAuth 本地回调失败：%w", err)
	}
	mux := http.NewServeMux()
	mux.HandleFunc("/callback", b.handleCallback)
	srv := &http.Server{Handler: mux, ReadHeaderTimeout: 5 * time.Second}
	b.listener = ln
	b.server = srv
	b.redirectURL = "http://" + ln.Addr().String() + "/callback"
	go func() { _ = srv.Serve(ln) }()
	return b.redirectURL, nil
}

// ensureFixedCallback 为预注册 OAuth 启动固定地址的 loopback 回调监听。
func (b *OAuthBroker) ensureFixedCallback(raw string) (string, error) {
	if err := validateCallbackURI(raw); err != nil {
		return "", err
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if _, ok := b.fixed[raw]; ok {
		return raw, nil
	}
	u, err := url.Parse(raw)
	if err != nil {
		return "", err
	}
	ln, err := net.Listen("tcp", u.Host)
	if err != nil {
		return "", fmt.Errorf("ark/mcp: 监听 OAuth 回调 %s 失败（端口可能被占用）：%w", raw, err)
	}
	mux := http.NewServeMux()
	mux.HandleFunc(u.Path, b.handleCallback)
	srv := &http.Server{Handler: mux, ReadHeaderTimeout: 5 * time.Second}
	b.fixed[raw] = &fixedCallback{listener: ln, server: srv}
	go func() { _ = srv.Serve(ln) }()
	return raw, nil
}

// callbackURI 返回该 server 使用的 OAuth 回调地址：预注册用固定地址，DCR 用共享随机端口。
func (b *OAuthBroker) callbackURI(spec ServerSpec) (string, error) {
	if spec.Auth.IsPreregistered() {
		return b.ensureFixedCallback(spec.Auth.CallbackURI())
	}
	return b.redirectURI()
}

func (b *OAuthBroker) handleCallback(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	res := callbackResult{
		code:    q.Get("code"),
		state:   q.Get("state"),
		iss:     q.Get("iss"),
		errCode: q.Get("error"),
		errDesc: q.Get("error_description"),
	}
	select {
	case b.results <- res:
	default:
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	if res.errCode != "" {
		fmt.Fprintf(w, "<h3>Ark 授权失败</h3><p>%s: %s</p>", res.errCode, res.errDesc)
		return
	}
	fmt.Fprint(w, "<h3>Ark 授权成功</h3><p>可以关闭这个页面并返回 Ark。</p>")
}

func (b *OAuthBroker) beginInteractive(id string, ctx context.Context) func() {
	b.mu.Lock()
	b.interactive[id] = ctx
	b.mu.Unlock()
	return func() {
		b.mu.Lock()
		if b.interactive[id] == ctx {
			delete(b.interactive, id)
		}
		b.mu.Unlock()
	}
}

func (b *OAuthBroker) isInteractive(id string) bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	_, ok := b.interactive[id]
	return ok
}

func (b *OAuthBroker) hasToken(id string) bool {
	if b == nil || b.store == nil {
		return false
	}
	rec, ok := b.store.get(id)
	return ok && rec.token() != nil
}

func (b *OAuthBroker) fetcherFor(id string) auth.AuthorizationCodeFetcher {
	return func(ctx context.Context, args *auth.AuthorizationArgs) (*auth.AuthorizationResult, error) {
		b.authMu.Lock()
		defer b.authMu.Unlock()

		b.mu.Lock()
		interactive, ok := b.interactive[id]
		b.mu.Unlock()
		if !ok {
			return nil, fmt.Errorf("%w: %s", errAuthRequired, id)
		}
		if b.openBrowser == nil {
			return nil, errors.New("ark/mcp: 未配置浏览器打开方式")
		}
		if err := b.openBrowser(args.URL); err != nil {
			return nil, fmt.Errorf("ark/mcp: 打开授权页面失败：%w（可手动打开：%s）", err, args.URL)
		}

		waitCtx, cancel := context.WithCancel(ctx)
		defer cancel()
		stop := context.AfterFunc(interactive, cancel)
		defer stop()
		select {
		case res := <-b.results:
			if res.errCode != "" {
				return nil, fmt.Errorf("ark/mcp: 授权失败：%s %s", res.errCode, res.errDesc)
			}
			return &auth.AuthorizationResult{
				Code:  res.code,
				State: res.state,
				Iss:   res.iss,
			}, nil
		case <-waitCtx.Done():
			return nil, waitCtx.Err()
		}
	}
}

// newHandler 为指定 server 构造 MCP OAuth 授权码处理器：
// 配置了 client_id 时走预注册 OAuth，否则走 DCR。
func (b *OAuthBroker) newHandler(id string, spec ServerSpec) (*auth.AuthorizationCodeHandler, error) {
	redirectURL, err := b.callbackURI(spec)
	if err != nil {
		return nil, err
	}
	preregistered := spec.Auth.IsPreregistered()
	clientID, clientSecret := "", ""
	if preregistered {
		clientID = strings.TrimSpace(spec.Auth.ClientID)
		clientSecret = strings.TrimSpace(spec.Auth.ClientSecret)
	}
	var initial oauth2.TokenSource
	if rec, ok := b.store.get(id); ok && rec.token() != nil {
		if !preregistered {
			clientID, clientSecret = rec.ClientID, rec.ClientSecret
		}
		cfg := &oauth2.Config{
			ClientID:     clientID,
			ClientSecret: clientSecret,
			Endpoint:     oauth2.Endpoint{TokenURL: rec.TokenURL},
		}
		initial = &savingTokenSource{
			base:  cfg.TokenSource(context.Background(), rec.token()),
			store: b.store,
			id:    id,
		}
	}
	cfg := &auth.AuthorizationCodeHandlerConfig{
		RedirectURL:              redirectURL,
		AuthorizationCodeFetcher: b.fetcherFor(id),
		RequestRefreshToken:      true,
		InitialTokenSource:       initial,
		NewTokenSource: func(ctx context.Context, oauthCfg *oauth2.Config, tok *oauth2.Token) (oauth2.TokenSource, error) {
			rec, _ := b.store.get(id)
			if err := b.store.put(id, recordFromToken(tok, oauthCfg, rec)); err != nil {
				return nil, err
			}
			return &savingTokenSource{
				base:  oauthCfg.TokenSource(ctx, tok),
				store: b.store,
				id:    id,
			}, nil
		},
	}
	if preregistered {
		creds := &oauthex.ClientCredentials{ClientID: clientID}
		if clientSecret != "" {
			creds.ClientSecretAuth = &oauthex.ClientSecretAuth{ClientSecret: clientSecret}
		}
		cfg.PreregisteredClient = creds
	} else {
		cfg.DynamicClientRegistrationConfig = &auth.DynamicClientRegistrationConfig{
			Metadata: &oauthex.ClientRegistrationMetadata{
				ClientName:              "Ark",
				ApplicationType:         "native",
				RedirectURIs:            []string{redirectURL},
				GrantTypes:              []string{"authorization_code", "refresh_token"},
				TokenEndpointAuthMethod: "none",
			},
		}
	}
	return auth.NewAuthorizationCodeHandler(cfg)
}

// ClearToken 删除某个 server 的 OAuth 凭据，下次连接需要重新授权。
func (b *OAuthBroker) ClearToken(id string) error {
	if b == nil {
		return nil
	}
	return b.store.delete(id)
}
