package graph

import (
	"context"

	"github.com/Gratheon/swarm-api/graph/model"
)

// AddCalendarEvent is the resolver for the addCalendarEvent field.
func (r *mutationResolver) AddCalendarEvent(ctx context.Context, event model.CalendarEventInput) (*model.CalendarItem, error) {
	uid := ctx.Value("userID").(string)
	return (&model.CalendarEvent{
		Db:     r.Resolver.Db,
		UserID: uid,
	}).Create(event)
}

// DeleteCalendarEvent is the resolver for the deleteCalendarEvent field.
func (r *mutationResolver) DeleteCalendarEvent(ctx context.Context, id string) (bool, error) {
	uid := ctx.Value("userID").(string)
	return (&model.CalendarEvent{
		Db:     r.Resolver.Db,
		UserID: uid,
	}).Delete(ctx, id)
}
