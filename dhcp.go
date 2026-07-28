package omada

import (
	"context"
	"fmt"
)

type dhcpReservationResponse struct {
	ErrorCode int    `json:"errorCode"`
	Msg       string `json:"msg"`
	Result    struct {
		TotalRows   int               `json:"totalRows"`
		CurrentPage int               `json:"currentPage"`
		CurrentSize int               `json:"currentSize"`
		Data        []DhcpReservation `json:"data"`
		LimitEnable bool              `json:"limitEnable"`
	} `json:"result"`
}

type DhcpReservation struct {
	ID                   string `json:"id"`
	Description          string `json:"description,omitempty"`
	NetID                string `json:"netId"`
	Mac                  string `json:"mac"`
	IP                   string `json:"ip"`
	Status               bool   `json:"status"`
	NetName              string `json:"netName"`
	ExportToIPMacBinding bool   `json:"exportToIpMacBinding"`
	ClientName           string `json:"clientName"`
}

func (c *Controller) GetDhcpReservations(ctx context.Context) ([]DhcpReservation, error) {
	c.mu.Lock()
	defer c.mu.Unlock()

	path := fmt.Sprintf("api/v2/sites/%s/setting/service/dhcp", c.siteId)

	return paginate(func(page, pageSize int) ([]DhcpReservation, int, error) {
		res, err := invokeRequest[dhcpReservationResponse](c, ctx, path, pageParams(page, pageSize))
		if err != nil {
			return nil, 0, err
		}
		if res.ErrorCode != 0 {
			return nil, 0, fmt.Errorf("failed to get list of dhcp reservation: code='%d', message='%s'", res.ErrorCode, res.Msg)
		}
		return res.Result.Data, res.Result.TotalRows, nil
	})
}
