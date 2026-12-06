package store

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
)

func TestWebhookCredentialRepo_SameNameTwoTenants(t *testing.T) {
	repo := NewWebhookCredentialRepo(NewTestSQLite(t))
	ctx := context.Background()
	if _, err := repo.Create(ctx, "A", "hook", "secret-a"); err != nil {
		t.Fatal(err)
	}
	if _, err := repo.Create(ctx, "B", "hook", "secret-b"); err != nil {
		t.Fatal(err)
	}
	if _, err := repo.Create(ctx, "A", "hook", "x"); !errors.Is(err, ErrWebhookCredentialExists) {
		t.Fatalf("duplicate err = %v", err)
	}
	got, err := repo.GetByName(ctx, "A", "hook")
	if err != nil || got.Secret != "secret-a" {
		t.Fatalf("got %+v, %v", got, err)
	}
}

func TestWebhookCredentialRepo_CrossTenantGetDelete(t *testing.T) {
	repo := NewWebhookCredentialRepo(NewTestSQLite(t))
	ctx := context.Background()
	ref, err := repo.Create(ctx, "A", "hook", "secret-a")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := repo.Get(ctx, "B", ref); !errors.Is(err, ErrWebhookCredentialNotFound) {
		t.Fatalf("B get err = %v", err)
	}
	if err := repo.Delete(ctx, "B", ref); !errors.Is(err, ErrWebhookCredentialNotFound) {
		t.Fatalf("B delete err = %v", err)
	}
	got, err := repo.Get(ctx, "A", ref)
	if err != nil || got.Secret != "secret-a" {
		t.Fatalf("got %+v, %v", got, err)
	}
	if err := repo.Delete(ctx, "A", ref); err != nil {
		t.Fatal(err)
	}
	if _, err := repo.Get(ctx, "A", ref); !errors.Is(err, ErrWebhookCredentialNotFound) {
		t.Fatalf("after delete err = %v", err)
	}
}

func TestWebhookCredentialRepo_ListHidesSecret(t *testing.T) {
	repo := NewWebhookCredentialRepo(NewTestSQLite(t))
	ctx := context.Background()
	ref, err := repo.Create(ctx, "A", "hook", "top-secret-value")
	if err != nil {
		t.Fatal(err)
	}
	list, err := repo.List(ctx, "A")
	if err != nil || len(list) != 1 {
		t.Fatalf("list = %v, %v", list, err)
	}
	if list[0].Name != "hook" || list[0].Reference != ref {
		t.Fatalf("summary = %+v", list[0])
	}
	if strings.Contains(fmt.Sprintf("%+v", list), "top-secret-value") {
		t.Fatal("secret leaked in list")
	}
}
