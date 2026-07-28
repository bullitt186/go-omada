package omada

import (
	"context"
	"fmt"
	"sort"
)

type GetNetworksResponse struct {
	ErrorCode int    `json:"errorCode"`
	Msg       string `json:"msg"`
	Result    struct {
		TotalRows   int            `json:"totalRows"`
		CurrentPage int            `json:"currentPage"`
		CurrentSize int            `json:"currentSize"`
		Data        []OmadaNetwork `json:"data"`
	} `json:"result"`
}

type OmadaNetwork struct {
	Id      string `json:"id"`
	Name    string `json:"name,omitempty"`
	Domain  string `json:"domain,omitempty"`
	Purpose string `json:"purpose"`
	Subnet  string `json:"gatewaySubnet"`
}

func (c *Controller) GetNetworks(ctx context.Context) ([]OmadaNetwork, error) {
	c.mu.Lock()
	defer c.mu.Unlock()

	path := fmt.Sprintf("api/v2/sites/%s/setting/lan/networks", c.siteId)

	networks, err := paginate(func(page, pageSize int) ([]OmadaNetwork, int, error) {
		res, err := invokeRequest[GetNetworksResponse](c, ctx, path, pageParams(page, pageSize))
		if err != nil {
			return nil, 0, err
		}
		if res.ErrorCode != 0 {
			return nil, 0, fmt.Errorf("failed to get list of networks: code='%d', message='%s'", res.ErrorCode, res.Msg)
		}
		return res.Result.Data, res.Result.TotalRows, nil
	})
	if err != nil {
		return nil, err
	}

	sort.Slice(networks, func(i, j int) bool {
		return networks[i].Name < networks[j].Name
	})

	return networks, nil

}
