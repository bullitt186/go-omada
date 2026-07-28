package omada

import (
	"context"
	"fmt"
	"sort"

	goversion "github.com/hashicorp/go-version"
)

// errAPIUnsupported is what the controller returns when an endpoint exists in
// the OpenAPI surface but this firmware does not implement it. Fusion reports
// a controller version of 6.2+, which normally selects the v2 clients
// endpoint, yet answers this for it.
const errAPIUnsupported = -1600

type clientsOpenAPIBody struct {
	Filters struct {
		Active bool `json:"active"`
	} `json:"filters"`
	Sorts                 struct{} `json:"sorts"`
	HideHealthUnsupported bool     `json:"hideHealthUnsupported"`
	Scope                 int      `json:"scope"`
	Page                  int      `json:"page"`
	PageSize              int      `json:"pageSize"`
}

type clientResponse struct {
	ErrorCode int    `json:"errorCode"`
	Msg       string `json:"msg"`
	Result    struct {
		TotalRows   int      `json:"totalRows"`
		CurrentPage int      `json:"currentPage"`
		CurrentSize int      `json:"currentSize"`
		Data        []Client `json:"data"`
	} `json:"result"`
}

type Client struct {
	Name     string `json:"name"`
	HostName string `json:"hostName,omitempty"`
	Ip       string `json:"ip"`
	MAC      string `json:"mac"`
	DnsName  string

	Active                    bool     `json:"active"`
	Activity                  int64    `json:"activity"`
	APMac                     string   `json:"apMac,omitempty"`
	APName                    string   `json:"apName,omitempty"`
	AuthStatus                int      `json:"authStatus"`
	Channel                   int      `json:"channel,omitempty"`
	ConnectDevType            string   `json:"connectDevType,omitempty"`
	ConnectedToWirelessRouter bool     `json:"connectedToWirelessRouter"`
	ConnectType               int      `json:"connectType,omitempty"`
	DeviceType                string   `json:"deviceType,omitempty"`
	Dot1xVlan                 int      `json:"dot1xVlan"`
	DownPacket                int64    `json:"downPacket"`
	Guest                     bool     `json:"guest"`
	HealthScore               int      `json:"healthScore"`
	IPV6List                  []string `json:"ipv6List"`
	LastSeen                  int64    `json:"lastSeen"`
	Manager                   bool     `json:"manager"`
	NetworkName               string   `json:"networkName,omitempty"`
	Port                      int      `json:"port"`
	PowerSave                 bool     `json:"powerSave"`
	RadioID                   int      `json:"radioId,omitempty"`
	RSSI                      int      `json:"rssi"`
	RXRate                    int64    `json:"rxRate,omitempty"`
	SignalLevel               int      `json:"signalLevel"`
	SignalRank                int      `json:"signalRank"`
	SNR                       int      `json:"snr"`
	SSID                      string   `json:"ssid,omitempty"`
	StackableSwitch           bool     `json:"stackableSwitch"`
	StandardPort              string   `json:"standardPort,omitempty"`
	Support5G2                bool     `json:"support5g2"`
	SwitchMac                 string   `json:"switchMac,omitempty"`
	SwitchName                string   `json:"switchName,omitempty"`
	TrafficDown               int64    `json:"trafficDown"`
	TrafficUp                 int64    `json:"trafficUp"`
	TXRate                    int64    `json:"txRate,omitempty"`
	UpPacket                  int64    `json:"upPacket"`
	Uptime                    int64    `json:"uptime"`
	VID                       int      `json:"vid"`
	WifiMode                  int      `json:"wifiMode,omitempty"`
	Wireless                  bool     `json:"wireless"`
}

func (c *Controller) GetClients(ctx context.Context) ([]Client, error) {
	c.mu.Lock()
	defer c.mu.Unlock()

	rows, err := paginate(func(page, pageSize int) ([]Client, int, error) {
		res, err := c.getClientsPage(ctx, page, pageSize)
		if err != nil {
			return nil, 0, err
		}
		if res.ErrorCode != 0 {
			return nil, 0, fmt.Errorf("failed to get list of clients: code='%d', message='%s'", res.ErrorCode, res.Msg)
		}
		return res.Result.Data, res.Result.TotalRows, nil
	})
	if err != nil {
		return nil, err
	}

	var clients []Client
	for _, client := range rows {
		if client.Ip == "" {
			continue
		}
		client.DnsName = makeDNSSafe(client.Name)
		clients = append(clients, client)
	}

	sort.Slice(clients, func(i, j int) bool {
		return clients[i].DnsName < clients[j].DnsName
	})

	return clients, nil

}

// getClientsPage fetches one page of clients from whichever endpoint this
// controller actually supports. Callers must hold c.mu.
func (c *Controller) getClientsPage(ctx context.Context, page, pageSize int) (*clientResponse, error) {

	minVer, _ := goversion.NewVersion("6.2.0")
	curVer, _ := goversion.NewVersion(c.controllerVer)
	openAPI := curVer != nil && curVer.GreaterThanOrEqual(minVer)

	if !openAPI {
		return c.getClientsLegacy(ctx, page, pageSize)
	}
	if c.useV1Clients {
		return c.getClientsOpenAPIV1(ctx, page, pageSize)
	}

	res, err := c.getClientsOpenAPI(ctx, page, pageSize)
	if err != nil {
		return nil, err
	}
	if res.ErrorCode == errAPIUnsupported {
		// Fusion advertises 6.2+ but has no v2 clients endpoint. Latch the
		// fallback so this costs one failed call, not one per refresh.
		c.useV1Clients = true
		return c.getClientsOpenAPIV1(ctx, page, pageSize)
	}
	return res, nil
}

func (c *Controller) getClientsLegacy(ctx context.Context, page, pageSize int) (*clientResponse, error) {
	path := fmt.Sprintf("api/v2/sites/%s/clients", c.siteId)
	queryParams := pageParams(page, pageSize)
	queryParams["filters.active"] = "true"
	return invokeRequest[clientResponse](c, ctx, path, queryParams)
}

func (c *Controller) getClientsOpenAPI(ctx context.Context, page, pageSize int) (*clientResponse, error) {
	path := fmt.Sprintf("openapi/v2/%s/sites/%s/clients", c.controllerId, c.siteId)
	body := clientsOpenAPIBody{
		HideHealthUnsupported: true,
		Scope:                 1,
		Page:                  page,
		PageSize:              pageSize,
	}
	body.Filters.Active = true
	return invokePostRequest[clientResponse](c, ctx, path, body)
}

// getClientsOpenAPIV1 is the GET-based clients endpoint that Fusion firmware
// serves in place of the v2 POST.
func (c *Controller) getClientsOpenAPIV1(ctx context.Context, page, pageSize int) (*clientResponse, error) {
	path := fmt.Sprintf("openapi/v1/%s/sites/%s/clients", c.controllerId, c.siteId)
	queryParams := map[string]string{
		"page":     fmt.Sprintf("%d", page),
		"pageSize": fmt.Sprintf("%d", pageSize),
	}
	return invokeGet[clientResponse](c, ctx, queryParams, path)
}
