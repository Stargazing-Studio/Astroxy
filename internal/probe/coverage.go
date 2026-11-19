package probe

type Coverage struct {
	Total       int `json:"total"`
	Healthy     int `json:"healthy"`
	Unavailable int `json:"unavailable"`
	Pending     int `json:"pending"`
	Stale       int `json:"stale"`
	Skipped     int `json:"skipped"`
}

func (c *Coverage) Add(state string) {
	c.Total++
	switch state {
	case "healthy":
		c.Healthy++
	case "unavailable":
		c.Unavailable++
	case "stale":
		c.Stale++
	case "skipped":
		c.Skipped++
	default:
		c.Pending++
	}
}

func MatrixCoverage(agents []Agent, rows []MatrixRow) map[string]*Coverage {
	out := make(map[string]*Coverage, len(agents))
	for _, a := range agents {
		out[a.ID] = &Coverage{}
	}
	for _, row := range rows {
		for _, a := range agents {
			out[a.ID].Add(row.Results[a.ID].State)
		}
	}
	return out
}
