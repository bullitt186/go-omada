package omada

import (
	"context"
	"fmt"
)

// getSites populates the site list. Callers must hold c.mu.
func (c *Controller) getSites(ctx context.Context) error {

	path := "api/v2/users/current"
	res, err := invokeRequest[currentUserResponse](c, ctx, path, nil)
	if err != nil {
		return err
	}

	if res.ErrorCode != 0 {
		return fmt.Errorf("failed to list sites: code='%d', message='%s'", res.ErrorCode, res.Msg)
	}

	c.Sites = make(map[string]string)
	for _, v := range res.Result.Privilege.Sites {
		c.Sites[v.Name] = v.Key
		c.setSite(v.Name)
	}

	return nil

}

func (c *Controller) SetSite(site string) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.setSite(site)
}

// setSite selects the active site. Callers must hold c.mu.
func (c *Controller) setSite(site string) error {
	siteId, ok := c.Sites[site]
	if !ok {
		return fmt.Errorf("site not found: %s", site)
	}
	c.siteId = siteId
	return nil
}
