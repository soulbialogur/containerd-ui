package ui

import (
	"containerd-ui/wsl"
	"testing"
)

func TestImagePullReference(t *testing.T) {
	tests := []struct {
		name  string
		image wsl.Image
		want  string
		ok    bool
	}{
		{
			name:  "tagged image",
			image: wsl.Image{Repository: "docker.io/library/alpine", Tag: "latest"},
			want:  "docker.io/library/alpine:latest",
			ok:    true,
		},
		{name: "untagged image", image: wsl.Image{Repository: "<none>", Tag: "<none>"}},
		{name: "missing tag", image: wsl.Image{Repository: "alpine"}},
		{name: "missing repository", image: wsl.Image{Tag: "latest"}},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			got, ok := imagePullReference(test.image)
			if got != test.want || ok != test.ok {
				t.Fatalf("imagePullReference(%+v) = (%q, %t), want (%q, %t)", test.image, got, ok, test.want, test.ok)
			}
		})
	}
}
