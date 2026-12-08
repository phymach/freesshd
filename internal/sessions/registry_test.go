package sessions

import "testing"

func TestRegistry(t *testing.T) {
	r := NewRegistry()
	closed := map[uint64]bool{}
	a := r.Add("SSH", "1.1.1.1:1", func() { closed[1] = true })
	b := r.Add("Telnet", "2.2.2.2:2", func() { closed[2] = true })
	c := r.Add("SSH", "3.3.3.3:3", func() { closed[3] = true })
	if r.Count("SSH") != 2 || r.Count("Telnet") != 1 {
		t.Fatal("count")
	}
	r.SetUser(a, "alice")
	r.AddService(a, "shell")
	r.AddService(a, "shell")
	r.AddService(a, "sftp")
	l := r.List()
	if len(l) != 3 || l[0].ID != a || l[1].ID != b || l[2].ID != c {
		t.Fatalf("list order %+v", l)
	}
	if l[0].User != "alice" || len(l[0].Services) != 2 {
		t.Fatalf("entry %+v", l[0])
	}
	l[0].Services[0] = "mutated"
	if r.List()[0].Services[0] != "shell" {
		t.Fatal("List must return copies")
	}
	if !r.Close(b) || !closed[2] {
		t.Fatal("close")
	}
	if r.Close(999) {
		t.Fatal("close unknown")
	}
	r.CloseAll("SSH")
	if !closed[1] || !closed[3] {
		t.Fatal("close all")
	}
	r.Remove(a)
	if r.Count("SSH") != 1 {
		t.Fatal("remove")
	}
}
