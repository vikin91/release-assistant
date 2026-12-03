package release

import "strconv"

// Reviewable reports whether the check belongs in the final tag review list.
func (c Check) Reviewable() bool {
	return c.Result() == No || c.Running()
}

// ExecutionKey identifies the exact report that can receive a local review.
func (c ValidationCheck) ExecutionKey() string {
	if c.ID > 0 {
		return "check:" + strconv.FormatInt(c.ID, 10)
	}
	if c.StatusID > 0 {
		return "status:" + strconv.FormatInt(c.StatusID, 10)
	}
	return ""
}

// ExecutionKey uses the GitHub check ID so a verified Konflux row and its
// corresponding GitHub row share the same review.
func (r Run) ExecutionKey() string {
	if r.ID == "" {
		return ""
	}
	if r.CheckID > 0 {
		return ValidationCheck{ID: r.CheckID}.ExecutionKey()
	}
	return "konflux:" + r.ID
}
