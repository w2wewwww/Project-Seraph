package postgres

import "context"

// UniqueUserID resolves an implicit editor target only when exactly one account exists.
func (s *Store) UniqueUserID(ctx context.Context) (int64, bool, error) {
	rows, err := s.database(ctx).Query(ctx, `SELECT user_id FROM accounts ORDER BY user_id LIMIT 2`)
	if err != nil {
		return 0, false, err
	}
	defer rows.Close()
	var uid int64
	count := 0
	for rows.Next() {
		if err := rows.Scan(&uid); err != nil {
			return 0, false, err
		}
		count++
	}
	if err := rows.Err(); err != nil {
		return 0, false, err
	}
	if count != 1 {
		return uid, false, nil
	}
	return uid, true, nil
}
