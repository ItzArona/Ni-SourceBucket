package database

import (
	"context"
	"strings"

	"ni-sourcebucket/internal/domain"
)

func (r *Repository) ListProjectsByIDs(ctx context.Context, ids []string) ([]domain.Project, error) {
	if len(ids) == 0 {
		return []domain.Project{}, nil
	}
	for _, id := range ids {
		if id == "*" {
			return r.ListProjects(ctx, "")
		}
	}
	placeholders := make([]string, len(ids))
	args := make([]any, len(ids))
	for i, id := range ids {
		placeholders[i] = "?"
		args[i] = id
	}
	query := "SELECT " + projectColumns + " FROM projects WHERE id IN (" + strings.Join(placeholders, ",") + ") ORDER BY updated_at DESC,id"
	rows, err := r.executor.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []domain.Project{}
	for rows.Next() {
		p, err := scanProject(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

func (s *Store) ListProjectsByIDs(ctx context.Context, ids []string) ([]domain.Project, error) {
	return s.Repository(nil).ListProjectsByIDs(ctx, ids)
}
