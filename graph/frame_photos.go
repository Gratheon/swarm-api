package graph

import (
	"context"
	"strconv"

	logger "github.com/Gratheon/log-lib-go"
	"github.com/Gratheon/swarm-api/graph/model"
)

// moveFramePhotos tells image-splitter that frames are in another hive now.
// WHY: image-splitter counts bees of a hive by its photos and does not know where the frames are.
// The caller waits for the result, so the bee counts are right when the client reloads them.
// A failure is only logged, because the frames are already moved.
func (r *Resolver) moveFramePhotos(ctx context.Context, userID string, hiveID string, frameIDs []string) {
	if r.Services == nil {
		return
	}

	sideIDs, err := (&model.Frame{Db: r.Db, UserID: userID}).ListSideIDs(ctx, frameIDs)
	if err == nil && len(sideIDs) > 0 {
		var owner, hive int
		if owner, err = strconv.Atoi(userID); err == nil {
			if hive, err = strconv.Atoi(hiveID); err == nil {
				err = r.Services.Call(ctx, serviceImageSplitter, "move-frame-photos", map[string]interface{}{
					"userId":       owner,
					"hiveId":       hive,
					"frameSideIds": sideIDs,
				})
			}
		}
	}
	if err != nil {
		logger.ErrorWithContext(ctx, "failed to move frame photos to hive "+hiveID+": "+err.Error())
	}
}
