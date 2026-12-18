package agent

import (
	"strings"
	"testing"
)

func TestDockerMirrorSources(t *testing.T) {
	t.Setenv("CPANEL_DOCKER_REGISTRY_MIRRORS", "")
	t.Setenv("CPANEL_ALIYUN_DOCKER_MIRROR", "")
	mirrors := dockerRegistryMirrors()
	joined := strings.Join(mirrors, ",")
	for _, want := range []string{"docker.mirrors.ustc.edu.cn", "mirror.ccs.tsinghua.edu.cn", "docker.mirrors.pku.edu.cn", "mirror.ccs.tencentyun.com", "docker.m.daocloud.io", "docker.1ms.run"} {
		if !strings.Contains(joined, want) {
			t.Fatalf("missing mirror %s in %v", want, mirrors)
		}
	}
	t.Setenv("CPANEL_ALIYUN_DOCKER_MIRROR", "https://abcd1234.mirror.aliyuncs.com/")
	mirrors = dockerRegistryMirrors()
	if mirrors[0] != "abcd1234.mirror.aliyuncs.com" {
		t.Fatalf("aliyun mirror not first: %v", mirrors)
	}
	if ref, ok := mirrorImageRef("nginx:latest", "docker.mirrors.ustc.edu.cn"); !ok || ref != "docker.mirrors.ustc.edu.cn/library/nginx:latest" {
		t.Fatalf("mirror ref = %q %v", ref, ok)
	}
	if _, ok := mirrorImageRef("registry.example.com/app:1", "docker.mirrors.ustc.edu.cn"); ok {
		t.Fatal("non-Docker-Hub image should not use mirror")
	}
}
