package db

import "testing"

func TestInstanceIDIsStableAndPerDatabase(t *testing.T) {
	a, _ := freshDB(t)
	b, _ := freshDB(t)
	if _, err := Migrate(ctx(t), a); err != nil {
		t.Fatal(err)
	}
	if _, err := Migrate(ctx(t), b); err != nil {
		t.Fatal(err)
	}
	ida, err := InstanceID(ctx(t), a)
	if err != nil || len(ida) != 32 {
		t.Fatalf("InstanceID = %q, %v; want 32 hex characters", ida, err)
	}
	again, _ := InstanceID(ctx(t), a)
	if again != ida {
		t.Errorf("InstanceID changed: %q then %q", ida, again)
	}
	if idb, _ := InstanceID(ctx(t), b); idb == ida {
		t.Errorf("two databases share instance ID %q", ida)
	}
	// One row only.
	if _, err := a.Exec(ctx(t), `INSERT INTO instance DEFAULT VALUES`); err == nil {
		t.Error("a second instance row was accepted")
	}
}
