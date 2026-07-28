package omada

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/cookiejar"
	"net/url"
	"os"
	"strconv"
	"sync"
	"time"
)

type Controller struct {
	// mu serialises every operation that touches session state. It is a
	// pointer so New can keep returning a Controller by value. Without it a
	// caller refreshing the session concurrently with a data fetch can swap
	// the cookie jar out from under an in-flight request.
	mu *sync.Mutex

	httpClient    *http.Client
	baseURL       string
	controllerId  string
	controllerVer string
	token         string
	siteId        string
	Sites         map[string]string
	user          string
	pass          string

	// useV1Clients latches on once the controller has told us the v2 clients
	// endpoint is unsupported, so the fallback costs one failed call, not one
	// per refresh.
	useV1Clients bool
}

type ControllerInfo struct {
	ErrorCode int    `json:"errorCode"`
	Msg       string `json:"msg"`
	Result    struct {
		ControllerVer string `json:"controllerVer"`
		APIVer        string `json:"apiVer"`
		Configured    bool   `json:"configured"`
		Type          int    `json:"type"`
		SupportApp    bool   `json:"supportApp"`
		OmadacID      string `json:"omadacId"`
	} `json:"result"`
}

type LoginBody struct {
	Username string `json:"username"`
	Password string `json:"password"`
}

type LoginResponse struct {
	ErrorCode int    `json:"errorCode"`
	Msg       string `json:"msg"`
	Result    struct {
		RoleType int    `json:"roleType"`
		Token    string `json:"token"`
	} `json:"result"`
}

type currentUserResponse struct {
	ErrorCode int    `json:"errorCode"`
	Msg       string `json:"msg"`
	Result    struct {
		ID         string `json:"id"`
		Type       int    `json:"type"`
		RoleType   int    `json:"roleType"`
		Name       string `json:"name"`
		OmadacID   string `json:"omadacId"`
		Adopt      bool   `json:"adopt"`
		Manage     bool   `json:"manage"`
		License    bool   `json:"license"`
		SiteManage bool   `json:"siteManage"`
		Privilege  struct {
			Sites       []Sites
			LastVisited string `json:"lastVisited"`
			All         bool   `json:"all"`
		} `json:"privilege"`
		Disaster     int  `json:"disaster"`
		NeedFeedback bool `json:"needFeedback"`
		DefaultSite  bool `json:"defaultSite"`
		ForceModify  bool `json:"forceModify"`
		Dbnormal     bool `json:"dbnormal"`
	} `json:"result"`
}

type Sites struct {
	Name string `json:"name"`
	Key  string `json:"key"`
}

func New(baseURL string) Controller {
	jar, _ := cookiejar.New(nil)

	v, _ := os.LookupEnv("OMADA_DISABLE_HTTPS_VERIFICATION")
	disableHttpsVerification, _ := strconv.ParseBool(v)

	transport := &http.Transport{
		TLSClientConfig: &tls.Config{InsecureSkipVerify: disableHttpsVerification},
	}
	httpClient := &http.Client{
		Jar:       jar,
		Timeout:   (30 * time.Second),
		Transport: transport,
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}

	return Controller{
		mu:         &sync.Mutex{},
		httpClient: httpClient,
		baseURL:    baseURL,
	}
}

func (c *Controller) GetControllerInfo(ctx context.Context) error {
	c.mu.Lock()
	defer c.mu.Unlock()

	// /api/info is unauthenticated, so this deliberately bypasses fetch: there
	// is no session to refresh yet, and callers already retry on failure.
	address, err := url.JoinPath(c.baseURL, "/api/info")
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, address, nil)
	if err != nil {
		return err
	}
	req.Header.Set("Accept", "application/json")

	res, err := c.httpClient.Do(req)
	if err != nil {
		return err
	}
	defer res.Body.Close()

	if res.StatusCode != http.StatusOK {
		return fmt.Errorf("status code: %d", res.StatusCode)
	}

	var infoResponse ControllerInfo
	if err := json.NewDecoder(res.Body).Decode(&infoResponse); err != nil {
		return err
	}

	if infoResponse.ErrorCode != 0 {
		err = fmt.Errorf("failed to get controller info: code='%d', message='%s'", infoResponse.ErrorCode, infoResponse.Msg)
		return err
	}

	c.controllerId = infoResponse.Result.OmadacID
	c.controllerVer = infoResponse.Result.ControllerVer
	return nil

}

func (c *Controller) Login(ctx context.Context, user string, pass string) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.login(ctx, user, pass)
}

// login performs the web login. Callers must hold c.mu.
func (c *Controller) login(ctx context.Context, user string, pass string) error {

	c.user = user
	c.pass = pass

	endpoint, err := url.JoinPath(c.baseURL, c.controllerId, "/api/v2/login")
	if err != nil {
		return err
	}

	loginBody := LoginBody{
		Username: user,
		Password: pass,
	}

	loginJSON, err := json.Marshal(loginBody)
	if err != nil {
		return err
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewBuffer(loginJSON))
	if err != nil {
		return err
	}

	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Omada-Request-Source", "web-local")
	res, err := c.httpClient.Do(req)
	if err != nil {
		return err
	}
	defer res.Body.Close()

	if res.StatusCode != http.StatusOK {
		err = fmt.Errorf("status code: %d", res.StatusCode)
		return err
	}

	var login LoginResponse
	if err := json.NewDecoder(res.Body).Decode(&login); err != nil {
		return err
	}

	if login.ErrorCode != 0 {
		return fmt.Errorf("omada controller login error, code: %d, message: %s", login.ErrorCode, login.Msg)
	}

	c.token = login.Result.Token

	err = c.getSites(ctx)
	if err != nil {
		return err
	}

	return nil

}

// refreshLogin discards the session and logs in again. Callers must hold c.mu
// — it replaces the cookie jar wholesale, which would otherwise strip the
// cookies off a request that is already in flight.
func (c *Controller) refreshLogin(ctx context.Context) error {
	jar, _ := cookiejar.New(nil)
	c.httpClient.Jar = jar
	return c.login(ctx, c.user, c.pass)
}
