package trip

import (
	"context"
	"fmt"

	sq "github.com/Masterminds/squirrel"
	"github.com/google/uuid"
)

// проверяем, была ли команда с этим command_id уже успешно обработана раньше
func (r *Repository) IsCommandProcessed(ctx context.Context, commandID uuid.UUID) (bool, error) {
	ctx, cancel := context.WithTimeout(ctx, r.queryTimeout)
	defer cancel()

	subQuery, args, err := psql.Select("1").
		From("processed_commands").
		Where(sq.Eq{"command_id": commandID}).
		ToSql()
	if err != nil {
		return false, fmt.Errorf("build check processed command query: %w", err)
	}

	var exists bool
	if err := r.querier(ctx).QueryRow(ctx, "SELECT EXISTS("+subQuery+")", args...).Scan(&exists); err != nil {
		return false, fmt.Errorf("check processed command: %w", err)
	}

	return exists, nil
}

// сохраняем command_id в таблице processed_commands в текущей транзакции;
// возвращает false, если такой command_id уже успели записать параллельно
func (r *Repository) SaveProcessedCommand(ctx context.Context, commandID, tripID uuid.UUID) (bool, error) {
	ctx, cancel := context.WithTimeout(ctx, r.queryTimeout)
	defer cancel()

	query, args, err := psql.Insert("processed_commands").
		Columns("command_id", "trip_id").
		Values(commandID, tripID).
		Suffix("ON CONFLICT (command_id) DO NOTHING").
		ToSql()
	if err != nil {
		return false, fmt.Errorf("build insert processed command query: %w", err)
	}

	tag, err := r.querier(ctx).Exec(ctx, query, args...)
	if err != nil {
		return false, fmt.Errorf("insert processed command: %w", err)
	}

	return tag.RowsAffected() > 0, nil
}
