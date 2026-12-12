package livelaravel

import "testing"

type permUser struct{ perms []string }

func (u *permUser) Can(p string) bool {
	for _, x := range u.perms {
		if x == p {
			return true
		}
	}
	return false
}

// can "name" asks the signed-in user's Can(string); a guest holds none.
func TestCanPermissionName(t *testing.T) {
	if ok, err := userCan(&permUser{perms: []string{"orders.edit"}}, "orders.edit"); !ok || err != nil {
		t.Fatalf("holder: %v %v", ok, err)
	}
	if ok, err := userCan(&permUser{}, "orders.edit"); ok || err != nil {
		t.Fatalf("other: %v %v", ok, err)
	}
	if ok, err := userCan(nil, "orders.edit"); ok || err != nil {
		t.Fatalf("guest: %v %v", ok, err)
	}
	if _, err := userCan(struct{}{}, "orders.edit"); err == nil {
		t.Fatal("a user without Can(string) must say so")
	}
}
