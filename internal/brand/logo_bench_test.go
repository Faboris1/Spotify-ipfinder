package brand

import (
	"fmt"
	"testing"
)

func BenchmarkRenderStraightBGRA(b *testing.B) {
	for _, size := range []int{16, 24, 32, 64} {
		dst := make([]uint32, size*size)
		b.Run(fmt.Sprintf("%dpx", size), func(b *testing.B) {
			b.ReportAllocs()
			for i := 0; i < b.N; i++ {
				RenderStraightBGRA(dst, size, StatusOK, -1)
			}
		})
	}
}

func BenchmarkRenderPremulBGRABytes(b *testing.B) {
	phases := []struct {
		name  string
		phase float64
	}{
		{"static", -1},
		{"scan", 0.33},
	}
	for _, size := range []int{28, 42, 56} {
		for _, p := range phases {
			name := fmt.Sprintf("%dpx_%s", size, p.name)
			b.Run(name, func(b *testing.B) {
				b.ReportAllocs()
				for i := 0; i < b.N; i++ {
					_ = RenderPremulBGRABytes(size, StatusScan, p.phase)
				}
			})
		}
	}
}
