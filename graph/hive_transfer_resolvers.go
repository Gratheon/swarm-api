package graph

import (
	"context"
	"errors"
	"strconv"
	"time"

	logger "github.com/Gratheon/log-lib-go"
	"github.com/Gratheon/swarm-api/graph/model"
	"github.com/Gratheon/swarm-api/publicerror"
)

const hiveTransferRetryInterval = time.Minute

func (r *Resolver) hiveTransferModel(ctx context.Context) *model.HiveTransfer {
	return &model.HiveTransfer{Db: r.Db, UserID: ctx.Value("userID").(string)}
}

// HiveTransfers is the resolver for the hiveTransfers field.
func (r *queryResolver) HiveTransfers(ctx context.Context) ([]*model.HiveTransfer, error) {
	return r.hiveTransferModel(ctx).List(ctx)
}

// HiveTransferPreview is the resolver for the hiveTransferPreview field.
func (r *queryResolver) HiveTransferPreview(ctx context.Context, token string) (*model.HiveTransferPreview, error) {
	return r.hiveTransferModel(ctx).Preview(ctx, token)
}

// CreateHiveTransfer is the resolver for the createHiveTransfer field.
func (r *mutationResolver) CreateHiveTransfer(ctx context.Context, hiveID string, recipientEmail string, scope *model.HiveTransferScope) (*model.HiveTransfer, error) {
	transfers := r.hiveTransferModel(ctx)
	transferScope := model.HiveTransferScopeHive
	if scope != nil {
		transferScope = *scope
	}
	transfer, token, err := transfers.Create(ctx, hiveID, recipientEmail, transferScope)
	if err != nil {
		return nil, err
	}

	err = r.Services.Call(ctx, serviceUserCycle, "hive-transfer-invitation", map[string]interface{}{
		"fromUserId":     transfer.UserID,
		"scope":          transfer.Scope,
		"recipientEmail": transfer.RecipientEmail,
		"hiveNumber":     transfer.HiveNumber,
		"token":          token,
	})
	if err == nil {
		return transfer, nil
	}

	// The link exists only in the email, without it the transfer is useless and would block a new one.
	// The request context may be the reason of the failure, so it is not reused.
	cleanupCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	if _, cancelErr := transfers.Cancel(cleanupCtx, transfer.ID); cancelErr != nil {
		logger.ErrorWithContext(ctx, "failed to cancel hive transfer "+transfer.ID+": "+cancelErr.Error())
	}

	var refusal *serviceError
	if errors.As(err, &refusal) && refusal.Code == "OWN_EMAIL" {
		return nil, publicerror.New("you already own this hive")
	}
	logger.ErrorWithContext(ctx, "failed to send hive transfer invitation: "+err.Error())
	return nil, publicerror.New("could not send the invitation, try again later")
}

// CancelHiveTransfer is the resolver for the cancelHiveTransfer field.
func (r *mutationResolver) CancelHiveTransfer(ctx context.Context, id string) (bool, error) {
	return r.hiveTransferModel(ctx).Cancel(ctx, id)
}

// DeclineHiveTransfer is the resolver for the declineHiveTransfer field.
func (r *mutationResolver) DeclineHiveTransfer(ctx context.Context, token string) (bool, error) {
	return r.hiveTransferModel(ctx).Decline(ctx, token)
}

// AcceptHiveTransfer is the resolver for the acceptHiveTransfer field.
func (r *mutationResolver) AcceptHiveTransfer(ctx context.Context, token string, apiaryID string) (*model.Hive, error) {
	transfers := r.hiveTransferModel(ctx)
	hives := &model.Hive{Db: r.Db, UserID: transfers.UserID}
	if err := enforceHiveCreationLimit(ctx, hives); err != nil {
		return nil, err
	}

	transfer, media, err := transfers.Accept(ctx, token, apiaryID)
	if err != nil {
		return nil, err
	}

	// The hive is already transferred, so slow or failing services must not fail the request
	go func(ctx context.Context) {
		r.syncHiveTransferMedia(ctx, media)
		if err := r.Services.Call(ctx, serviceUserCycle, "hive-transfer-accepted", map[string]interface{}{
			"fromUserId":     transfer.UserID,
			"scope":          transfer.Scope,
			"recipientEmail": transfer.RecipientEmail,
			"hiveNumber":     transfer.HiveNumber,
		}); err != nil {
			logger.ErrorWithContext(ctx, "failed to notify about accepted hive transfer: "+err.Error())
		}
	}(context.WithoutCancel(ctx))

	return hives.Get(strconv.Itoa(media.Media.HiveID))
}

func (r *Resolver) syncHiveTransferMedia(ctx context.Context, item *model.PendingHiveTransferMedia) {
	action := "transfer-hive-media"
	if item.Scope == model.HiveTransferScopeColony {
		action = "copy-inspection-media"
	}
	callErr := r.Services.Call(ctx, serviceImageSplitter, action, item.Media)
	if callErr != nil {
		logger.ErrorWithContext(ctx, "failed to hand over photos of hive transfer "+item.TransferID+", will retry: "+callErr.Error())
	}
	if err := (&model.HiveTransfer{Db: r.Db}).SaveMediaResult(ctx, item.TransferID, callErr == nil); err != nil {
		logger.ErrorWithContext(ctx, "failed to save photo hand-over of hive transfer "+item.TransferID+": "+err.Error())
	}
}

// RetryHiveTransferMedia hands over photos that could not be handed over on acceptance.
// It is safe to repeat: image-splitter skips photos that are already handed over or copied.
func (r *Resolver) RetryHiveTransferMedia(ctx context.Context) {
	ticker := time.NewTicker(hiveTransferRetryInterval)
	defer ticker.Stop()
	for {
		pending, err := (&model.HiveTransfer{Db: r.Db}).ListPendingMedia(ctx)
		if err != nil {
			logger.Error("failed to list pending hive transfer photos: " + err.Error())
		}
		for _, item := range pending {
			r.syncHiveTransferMedia(ctx, item)
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}
