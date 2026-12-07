package editor

import (
	"github.com/egoist/mygo/ui"
)

// makeSessionView wraps Session.Render in the callback shape ui.NewTester wants.
func makeSessionView(s *Session, readOnly bool) func(c *ui.Context) {
	return func(c *ui.Context) {
		w, _ := c.Size()
		s.Render(c, w, readOnly)
	}
}
