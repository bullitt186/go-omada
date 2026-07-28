package omada

import "strconv"

// defaultPageSize is the page size used for every paginated endpoint. The
// controller accepts far larger pages, but a Fusion gateway routinely resets
// the connection part-way through streaming an oversized response.
const defaultPageSize = 100

// maxPages bounds pagination so a controller that keeps reporting more rows
// than it actually returns cannot spin forever.
const maxPages = 100

// paginate calls getPage for successive pages until every row the controller
// reports has been collected.
//
// ponytail: sequential by design. Requesting pages concurrently would put
// several simultaneous requests on an appliance that already struggles with
// one, which is the exact failure this pagination exists to avoid.
func paginate[T any](getPage func(page, pageSize int) (rows []T, totalRows int, err error)) ([]T, error) {
	var all []T
	for page := 1; page <= maxPages; page++ {
		rows, totalRows, err := getPage(page, defaultPageSize)
		if err != nil {
			return nil, err
		}
		all = append(all, rows...)
		if len(rows) == 0 || len(all) >= totalRows {
			break
		}
	}
	return all, nil
}

// pageParams builds the query parameters the legacy api/v2 endpoints use.
func pageParams(page, pageSize int) map[string]string {
	return map[string]string{
		"currentPage":     strconv.Itoa(page),
		"currentPageSize": strconv.Itoa(pageSize),
	}
}
