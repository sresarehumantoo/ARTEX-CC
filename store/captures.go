package store

import (
	"context"
	"database/sql"
	"errors"

	"github.com/SREsAreHumanToo/ARTEX-CC/tools"
)

func (s *Store) RecordCommandCapture(ctx context.Context, taskID int64, c tools.CommandCapture) error {
	_, err := s.ExecContext(ctx, `
		INSERT INTO command_captures (task_id, evidence_id, command, description, sha256, output_offset)
		VALUES ($1, $2, $3, $4, $5, $6)`,
		taskID, c.EvidenceID, c.Command, c.Description, c.SHA256, c.OutputOffset)
	return err
}

func (s *Store) CommandCapture(ctx context.Context, taskID int64, evidenceID string) (*tools.CommandCapture, []string, error) {
	var id int64
	c := tools.CommandCapture{EvidenceID: evidenceID}
	err := s.QueryRowContext(ctx, `
		SELECT id, command, description, sha256, output_offset FROM command_captures
		WHERE task_id = $1 AND evidence_id = $2`, taskID, evidenceID).
		Scan(&id, &c.Command, &c.Description, &c.SHA256, &c.OutputOffset)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil, nil
	}
	if err != nil {
		return nil, nil, err
	}
	rows, err := s.QueryContext(ctx, `
		SELECT command, description FROM command_captures
		WHERE task_id = $1 AND id <= $2
		ORDER BY id DESC`, taskID, id)
	if err != nil {
		return nil, nil, err
	}
	defer rows.Close()
	var inputs []string
	for rows.Next() {
		var command, description string
		if err := rows.Scan(&command, &description); err != nil {
			return nil, nil, err
		}
		inputs = append(inputs, command, description)
	}
	return &c, inputs, rows.Err()
}
