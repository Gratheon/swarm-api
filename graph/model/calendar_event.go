package model

import (
	"context"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/Gratheon/swarm-api/publicerror"
	"github.com/jmoiron/sqlx"
)

const (
	calendarEventMaxLength  = 1000
	calendarEventDateLayout = "2006-01-02"
)

// CalendarEvent stores free-form text notes that a user attaches to a calendar day.
type CalendarEvent struct {
	Db     *sqlx.DB
	UserID string
}

type calendarEventRow struct {
	ID   string `db:"id"`
	Date string `db:"event_date"`
	Text string `db:"text"`
}

func (r *CalendarEvent) Create(input CalendarEventInput) (*CalendarItem, error) {
	date, text, err := validateCalendarEvent(input, time.Now().UTC())
	if err != nil {
		return nil, err
	}

	id, err := insertReturningID(r.Db,
		`INSERT INTO calendar_events (user_id, event_date, text) VALUES ($1, $2, $3) RETURNING id`,
		r.UserID,
		date,
		text,
	)
	if err != nil {
		return nil, err
	}

	return calendarItemFromEvent(&calendarEventRow{ID: strconv.FormatInt(id, 10), Date: date, Text: text}), nil
}

func (r *CalendarEvent) Delete(ctx context.Context, id string) (bool, error) {
	result, err := r.Db.ExecContext(
		ctx,
		`UPDATE calendar_events SET active=FALSE, updated_at=CURRENT_TIMESTAMP WHERE id=$1 AND user_id=$2 AND active=TRUE`,
		id,
		r.UserID,
	)
	if err != nil {
		return false, err
	}
	rows, err := result.RowsAffected()
	if err != nil {
		return false, err
	}
	return rows > 0, nil
}

func (r *CalendarEvent) listItems(from time.Time, to time.Time) ([]*CalendarItem, error) {
	rows := []*calendarEventRow{}
	err := r.Db.Select(&rows,
		`SELECT id, to_char(event_date, 'YYYY-MM-DD') AS event_date, text
		 FROM calendar_events
		 WHERE user_id=$1 AND active=TRUE AND event_date >= $2 AND event_date <= $3
		 ORDER BY event_date ASC, id ASC`,
		r.UserID,
		from.Format(calendarEventDateLayout),
		to.Format(calendarEventDateLayout),
	)
	if err != nil {
		return nil, err
	}

	items := make([]*CalendarItem, 0, len(rows))
	for _, row := range rows {
		items = append(items, calendarItemFromEvent(row))
	}
	return items, nil
}

func validateCalendarEvent(input CalendarEventInput, now time.Time) (string, string, error) {
	date, err := time.Parse(calendarEventDateLayout, input.Date)
	if err != nil {
		return "", "", publicerror.New("invalid calendar event date, expected YYYY-MM-DD")
	}

	// The calendar query never returns days outside this window, so the event would be lost to the user.
	today := now.Truncate(24 * time.Hour)
	if date.Before(today.AddDate(-calendarRangeCapYears, 0, 0)) || date.After(today.AddDate(calendarRangeCapYears, 0, 0)) {
		return "", "", publicerror.New("calendar event date must be within one year from today")
	}

	text := strings.TrimSpace(input.Text)
	if text == "" {
		return "", "", publicerror.New("calendar event text is required")
	}
	if utf8.RuneCountInString(text) > calendarEventMaxLength {
		return "", "", publicerror.Errorf("calendar event text must be at most %d characters", calendarEventMaxLength)
	}

	return date.Format(calendarEventDateLayout), text, nil
}

func calendarItemFromEvent(row *calendarEventRow) *CalendarItem {
	sourceID := row.ID
	return &CalendarItem{
		ID:         "custom-event:" + row.ID,
		Kind:       CalendarItemKindUserEvent,
		SourceType: CalendarItemSourceTypeCustomEvent,
		Date:       row.Date,
		Label: &CalendarItemLabel{
			TranslationKey: "calendar.item.custom_event",
			Fallback:       row.Text,
		},
		Source: &CalendarSourceContext{
			SourceType: CalendarItemSourceTypeCustomEvent,
			SourceID:   &sourceID,
		},
	}
}
