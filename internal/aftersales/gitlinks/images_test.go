package gitlinks

import (
	"github.com/stretchr/testify/require"
	"testing"
)

func TestImagePaths(t *testing.T) {
	body := []byte("![menu](./images/a.png)\n\n<img src='./images/b.jpg' />\n\n```html\n<img src='./images/c.png'>\n```\n\n<img src='https://example.com/x.png'>\n\n![escape](../../outside.png)\n\n![query](images/d.png?x=1)\n\n`<img src='images/e.png'>`\n\n<!-- <img src='images/f.png'> -->")
	var paths []string
	for _, ref := range ImageRefs("00_产品事实/系统/手册.md", body) {
		paths = append(paths, ref.Path)
	}
	require.Equal(t, []string{"00_产品事实/系统/images/a.png", "00_产品事实/系统/images/b.jpg"}, paths)
}
