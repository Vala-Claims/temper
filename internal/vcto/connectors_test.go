package vcto

import (
	"context"
	"fmt"
	"slices"
	"testing"
)

func TestGitHubPages(t *testing.T) {
	for _, complete := range []bool{true, false} {
		t.Run(fmt.Sprint(complete), func(t *testing.T) {
			got, err := readGitHub(context.Background(), "demo/api", func(_ context.Context, args ...string) ([]byte, error) {
				if !slices.Contains(args, "--paginate") || !slices.Contains(args, "--slurp") || !slices.Contains(args, "owner=demo") {
					t.Fatalf("unexpected gh args: %v", args)
				}
				first := `{"data":{"repository":{"nameWithOwner":"Demo/API","pullRequests":{"nodes":[{"number":1,"title":"First","headRefName":"first","headRefOid":"abc"}],"pageInfo":{"hasNextPage":true,"endCursor":"next"}}}}}`
				last := `{"data":{"repository":{"nameWithOwner":"Demo/API","pullRequests":{"nodes":[{"number":2,"title":"Second","isDraft":true,"headRefName":"second","headRefOid":"def"}],"pageInfo":{"hasNextPage":false}}}}}`
				if !complete {
					return []byte("[" + first + "]"), nil
				}
				return []byte("[" + first + "," + last + "]"), nil
			})
			if !complete {
				if err == nil || got != nil {
					t.Fatalf("accepted partial pages: %+v %v", got, err)
				}
				return
			}
			if err != nil || len(got) != 2 || got[1].State != "draft" || got[1].Head != "def" {
				t.Fatalf("unexpected pages: %+v %v", got, err)
			}
		})
	}
}
