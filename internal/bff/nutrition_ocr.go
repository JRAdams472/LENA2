package bff

import (
	"context"
	"encoding/base64"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"github.com/graph-gophers/graphql-go"

	"github.com/JRAdams472/LENA2/internal/inventory/nutritionparse"
)

// processNutritionPhoto decodes the image, extracts text via OCR, parses
// the text into nutrients, and hands them to the inventory domain, which
// owns nutrient-type matching and the nutrient write path.
func processNutritionPhoto(ctx context.Context, inv InventoryService, ocr OCRClient, itemID int64, image []byte, by string) error {
	text, err := ocr.ExtractText(ctx, image)
	if err != nil {
		return fmt.Errorf("ocr extract text: %w", err)
	}

	parsed := nutritionparse.Parse(text)
	if len(parsed) == 0 {
		slog.Default().Info("nutrition ocr produced no parseable nutrients", "item_id", itemID)
		return nil
	}

	if err := inv.ApplyNutritionLabel(ctx, itemID, parsed, by); err != nil {
		return fmt.Errorf("apply nutrition label: %w", err)
	}
	return nil
}

// NutritionOCRAvailable reports whether this deployment accepts nutrition
// label photos for server-side OCR.
func (r *Resolver) NutritionOCRAvailable(ctx context.Context) (bool, error) {
	if _, err := userFromContext(ctx); err != nil {
		return false, err
	}
	return r.NutritionOCREnabled && r.OCRClient != nil, nil
}

// SubmitItemNutritionPhoto accepts a base64-encoded nutrition label photo,
// validates it, and queues the OCR + nutrient parsing as a background task.
// The mutation returns immediately once the job is queued.
func (r *Resolver) SubmitItemNutritionPhoto(ctx context.Context, args struct {
	ItemID      graphql.ID
	PhotoBase64 string
}) (bool, error) {
	u, err := userFromContext(ctx)
	if err != nil {
		return false, err
	}
	if !r.NutritionOCREnabled {
		return false, errUnavailablef("nutrition photo OCR is disabled on this deployment")
	}
	itemID, err := parseID(string(args.ItemID))
	if err != nil {
		return false, err
	}
	it, err := r.InventoryService.GetItemByID(ctx, itemID)
	if err != nil {
		return false, err
	}
	if !canModifyItem(it, u) {
		return false, forbiddenf("you can only modify items you submitted while they are pending")
	}

	photo := strings.TrimSpace(args.PhotoBase64)
	if photo == "" {
		return false, badInputf("photoBase64 is required")
	}
	decoded, err := base64.StdEncoding.DecodeString(photo)
	if err != nil {
		return false, badInputf("photoBase64 is not valid base64")
	}
	maxBytes := r.NutritionPhotoMaxBytes
	if maxBytes == 0 {
		maxBytes = 6 * 1024 * 1024
	}
	if len(decoded) > maxBytes {
		return false, badInputf("photo exceeds maximum size of %d bytes", maxBytes)
	}
	if sniffed, err := sniffUpload(decoded, ""); err != nil {
		return false, badInputf("photo rejected: %v", err)
	} else if sniffed == "application/pdf" {
		return false, badInputf("photo must be an image, not a pdf")
	}

	if r.OCRClient == nil {
		return false, errUnavailablef("nutrition photo OCR is disabled on this deployment")
	}
	if !r.uploadLimiter().allow(u.UserID) {
		return false, &clientError{msg: "too many uploads; try again later", code: codeBusy}
	}
	release := r.acquireOCRJob(u.UserID)
	if release == nil {
		return false, &clientError{msg: "a nutrition photo is already being processed for this user", code: codeBusy}
	}
	accepted := r.runAsync("nutrition-ocr", 30*time.Second, func(ctx context.Context) error {
		defer release()
		return processNutritionPhoto(ctx, r.InventoryService, r.OCRClient, itemID, decoded, u.Email)
	})
	if !accepted {
		release()
		return false, &clientError{msg: "server busy; try again shortly", code: codeBusy}
	}
	return true, nil
}
