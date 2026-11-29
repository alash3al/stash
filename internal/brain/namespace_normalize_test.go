package brain

import "testing"

func TestNormalizeNamespaceKeyMotionControlTwins(t *testing.T) {
	a := NormalizeNamespaceKey("/projects/motion-control")
	b := NormalizeNamespaceKey("/projects/motion/control")
	if a != b {
		t.Fatalf("motion-control twins should collide: %q vs %q", a, b)
	}
}

func TestNormalizeNamespaceKeyDistinct(t *testing.T) {
	if NormalizeNamespaceKey("/projects/motion-control") == NormalizeNamespaceKey("/projects/motion-core") {
		t.Fatal("distinct namespaces should not collide")
	}
}

func TestNormalizeNamespaceKeyShellPairs(t *testing.T) {
	pairs := [][2]string{
		{"/clients/hartwig-co", "/clients/hartwigco"},
		{"/clients/t4-devco", "/clients/t4devco"},
		{"/projects/tech-hub", "/projects/techhub"},
		{"/clients/west-porch", "/clients/westporch"},
	}
	for _, p := range pairs {
		if NormalizeNamespaceKey(p[0]) != NormalizeNamespaceKey(p[1]) {
			t.Fatalf("%q and %q should normalize the same", p[0], p[1])
		}
	}
}
