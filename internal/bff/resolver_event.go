package bff

import (
	"context"
	"log/slog"
	"strconv"
	"time"

	"github.com/graph-gophers/graphql-go"

	"github.com/JRAdams472/LENA2/internal/analytics"
	"github.com/JRAdams472/LENA2/internal/event"
	"github.com/JRAdams472/LENA2/internal/household"
	"github.com/JRAdams472/LENA2/internal/inventory"
	"github.com/JRAdams472/LENA2/internal/platform/currentuser"
	"github.com/JRAdams472/LENA2/internal/recipe"
)

// FoodEvent resolves a single event by ID, scoped to the caller's
// household; nil when the event does not exist or belongs elsewhere.
func (r *Resolver) FoodEvent(ctx context.Context, args struct{ ID graphql.ID }) (*foodEventResolver, error) {
	u, err := userFromContext(ctx)
	if err != nil {
		return nil, err
	}
	id, err := parseID(string(args.ID))
	if err != nil {
		return nil, err
	}
	ev, err := r.EventService.GetFoodEventByID(ctx, id, u.HouseholdID)
	if err != nil {
		return nil, err
	}
	recipes, err := r.EventService.ListEventRecipesForEvent(ctx, ev.FoodEventID, u.HouseholdID)
	if err != nil {
		return nil, err
	}
	stepsBy, err := r.eventStepsByEventRecipe(ctx, []int64{ev.FoodEventID}, u.HouseholdID)
	if err != nil {
		return nil, err
	}
	itemsBy, err := r.eventItemsByEventRecipe(ctx, []int64{ev.FoodEventID}, u.HouseholdID)
	if err != nil {
		return nil, err
	}
	// Snapshot items/ingredients join the recipe-children preload so
	// allergen flags and warning data batch-load with everything else.
	var snapshotItems []event.EventRecipeItem
	for _, its := range itemsBy {
		snapshotItems = append(snapshotItems, its...)
	}
	rc, err := loadRecipeChildren(ctx, r.childLoaders(), u.UserID, u.HouseholdID,
		distinctIDs(recipes, func(er event.EventRecipe) *int64 { return er.RecipeID }),
		distinctIDs(snapshotItems, func(it event.EventRecipeItem) *int64 { return it.ItemID }),
		distinctIDs(snapshotItems, func(it event.EventRecipeItem) *int64 { return it.IngredientID }))
	if err != nil {
		return nil, err
	}
	if err := r.mergeSnapshotUnits(ctx, rc, itemsBy); err != nil {
		return nil, err
	}
	return &foodEventResolver{ev: r.EventService, rec: r.RecipeService, up: r.UserPrefsService, inv: r.InventoryService, user: u, event: ev, as: r.allergySrc(u), recipes: recipes, rc: rc, stepsBy: stepsBy, itemsBy: itemsBy, loaded: true}, nil
}

// FoodEvents resolves a page of the caller's household events.
func (r *Resolver) FoodEvents(ctx context.Context, args struct {
	Page     int32
	PageSize int32
	Sort     *string
	SortDesc *bool
}) (*foodEventPageResolver, error) {
	u, err := userFromContext(ctx)
	if err != nil {
		return nil, err
	}
	page, pageSize := pageArgs(args.Page, args.PageSize)
	sortKey, sortDesc, err := sortArgs(args.Sort, args.SortDesc, "name", "eventDate")
	if err != nil {
		return nil, err
	}
	events, err := r.EventService.ListFoodEvents(ctx, u.HouseholdID, sortKey, sortDesc, pageSize, (page-1)*pageSize)
	if err != nil {
		return nil, err
	}
	total, err := r.EventService.CountFoodEvents(ctx, u.HouseholdID)
	if err != nil {
		return nil, err
	}
	eventIDs := distinctIDs(events, func(e event.FoodEvent) *int64 { return &e.FoodEventID })
	recipesByEvent := make(map[int64][]event.EventRecipe)
	if len(eventIDs) > 0 {
		recipes, err := r.EventService.ListEventRecipesByEvents(ctx, eventIDs, u.HouseholdID)
		if err != nil {
			return nil, err
		}
		for _, er := range recipes {
			recipesByEvent[er.FoodEventID] = append(recipesByEvent[er.FoodEventID], er)
		}
	}
	stepsBy, err := r.eventStepsByEventRecipe(ctx, eventIDs, u.HouseholdID)
	if err != nil {
		return nil, err
	}
	itemsBy, err := r.eventItemsByEventRecipe(ctx, eventIDs, u.HouseholdID)
	if err != nil {
		return nil, err
	}
	// Batch-load the recipes and snapshot children across the whole page
	// so nested item/ingredient/unit resolvers never issue a query per row.
	var pageRecipes []event.EventRecipe
	for _, ers := range recipesByEvent {
		pageRecipes = append(pageRecipes, ers...)
	}
	var snapshotItems []event.EventRecipeItem
	for _, its := range itemsBy {
		snapshotItems = append(snapshotItems, its...)
	}
	rc, err := loadRecipeChildren(ctx, r.childLoaders(), u.UserID, u.HouseholdID,
		distinctIDs(pageRecipes, func(er event.EventRecipe) *int64 { return er.RecipeID }),
		distinctIDs(snapshotItems, func(it event.EventRecipeItem) *int64 { return it.ItemID }),
		distinctIDs(snapshotItems, func(it event.EventRecipeItem) *int64 { return it.IngredientID }))
	if err != nil {
		return nil, err
	}
	if err := r.mergeSnapshotUnits(ctx, rc, itemsBy); err != nil {
		return nil, err
	}
	return &foodEventPageResolver{ev: r.EventService, rec: r.RecipeService, up: r.UserPrefsService, inv: r.InventoryService, user: u, events: events, recipesByEvent: recipesByEvent, rc: rc, as: r.allergySrc(u), stepsBy: stepsBy, itemsBy: itemsBy, page: page, pageSize: pageSize, total: int64ToInt32(total)}, nil
}

// EventTimeline computes the event's master schedule on read: load the
// slots and their recipe steps, then hand everything to the pure engine.
func (r *Resolver) EventTimeline(ctx context.Context, args struct {
	FoodEventID graphql.ID
}) (*eventTimelineResolver, error) {
	u, err := userFromContext(ctx)
	if err != nil {
		return nil, err
	}
	id, err := parseID(string(args.FoodEventID))
	if err != nil {
		return nil, err
	}
	ev, err := r.EventService.GetFoodEventByID(ctx, id, u.HouseholdID)
	if err != nil {
		return nil, err
	}
	recipes, err := r.EventService.ListEventRecipesForEvent(ctx, ev.FoodEventID, u.HouseholdID)
	if err != nil {
		return nil, err
	}
	// Recipe names come off the shared recipe rows; the scheduled steps
	// come off each slot's own snapshot so event-specific edits — and a
	// later recipe edit or deletion — never move a laid-out plan.
	var names map[int64]string
	recipeIDs := distinctIDs(recipes, func(er event.EventRecipe) *int64 { return er.RecipeID })
	if len(recipeIDs) > 0 {
		recs, err := r.RecipeService.GetRecipesByIDs(ctx, recipeIDs)
		if err != nil {
			return nil, err
		}
		names = make(map[int64]string, len(recs))
		for _, rec := range recs {
			names[rec.RecipeID] = rec.Name
		}
	}
	snapshot, err := r.EventService.ListEventRecipeStepsForEvents(ctx, []int64{ev.FoodEventID}, u.HouseholdID)
	if err != nil {
		return nil, err
	}
	stepsBy := make(map[int64][]event.EventRecipeStep)
	for _, st := range snapshot {
		stepsBy[st.EventRecipeID] = append(stepsBy[st.EventRecipeID], st)
	}
	slots := make([]event.TimelineRecipeInput, len(recipes))
	for i, er := range recipes {
		var steps []event.TimelineStepInput
		for _, s := range stepsBy[er.EventRecipeID] {
			steps = append(steps, event.TimelineStepInput{
				StepNumber:          s.StepNumber,
				Instruction:         s.Instruction,
				DurationMinutes:     s.DurationMinutes,
				StepType:            s.StepType,
				IsPassive:           s.IsPassive,
				DependsOnStepNumber: s.DependsOnStepNumber,
				Appliance:           s.Appliance,
			})
		}
		name := ""
		if er.RecipeID != nil {
			name = names[*er.RecipeID]
		}
		if name == "" {
			name = er.Notes
		}
		if name == "" {
			name = er.MealType
		}
		if name == "" {
			name = "Unnamed dish"
		}
		slots[i] = event.TimelineRecipeInput{
			EventRecipeID: er.EventRecipeID,
			Name:          name,
			TargetTime:    er.TargetTime,
			Servings:      er.Servings,
			BaseServings:  er.BaseServings,
			Steps:         steps,
		}
	}
	tl := event.BuildTimeline(ev, slots)
	return &eventTimelineResolver{tl: tl}, nil
}

// CreateFoodEvent creates a new event for the caller's household.
func (r *Resolver) CreateFoodEvent(ctx context.Context, args struct{ Input createFoodEventInput }) (*foodEventResolver, error) {
	u, err := userFromContext(ctx)
	if err != nil {
		return nil, err
	}
	granularity, err := checkedGranularity(args.Input.SlotGranularityMinutes)
	if err != nil {
		return nil, err
	}
	name, err := checkedName(args.Input.Name, "name")
	if err != nil {
		return nil, err
	}
	d, err := time.Parse(time.DateOnly, args.Input.EventDate)
	if err != nil {
		return nil, badInputf("invalid eventDate %q, want YYYY-MM-DD", args.Input.EventDate)
	}
	var ev event.FoodEvent
	err = r.unitOfWork().InTx(ctx, func(ctx context.Context) error {
		var err error
		ev, err = r.EventService.CreateFoodEvent(ctx, event.FoodEvent{
			HouseholdID:            u.HouseholdID,
			Name:                   name,
			EventDate:              d,
			SlotGranularityMinutes: granularity,
			IsActive:               true,
		}, u.Email)
		if err != nil {
			return err
		}
		return r.notifyMembers(ctx, u, household.KindEventCreated, &ev.FoodEventID)
	})
	if err != nil {
		return nil, err
	}
	return &foodEventResolver{ev: r.EventService, rec: r.RecipeService, up: r.UserPrefsService, inv: r.InventoryService, user: u, event: ev, as: r.allergySrc(u)}, nil
}

// UpdateFoodEvent modifies an existing household event.
func (r *Resolver) UpdateFoodEvent(ctx context.Context, args struct {
	ID    graphql.ID
	Input updateFoodEventInput
}) (*foodEventResolver, error) {
	u, err := userFromContext(ctx)
	if err != nil {
		return nil, err
	}
	id, err := parseID(string(args.ID))
	if err != nil {
		return nil, err
	}
	existing, err := r.EventService.GetFoodEventByID(ctx, id, u.HouseholdID)
	if err != nil {
		return nil, err
	}
	name := existing.Name
	if args.Input.Name != nil {
		name, err = checkedName(*args.Input.Name, "name")
		if err != nil {
			return nil, err
		}
	}
	day := existing.EventDate
	if args.Input.EventDate != nil {
		if d, err := time.Parse(time.DateOnly, *args.Input.EventDate); err == nil {
			day = d
		} else {
			return nil, badInputf("invalid eventDate %q, want YYYY-MM-DD", *args.Input.EventDate)
		}
	}
	granularity := existing.SlotGranularityMinutes
	if args.Input.SlotGranularityMinutes != nil {
		granularity, err = checkedGranularity(args.Input.SlotGranularityMinutes)
		if err != nil {
			return nil, err
		}
	}
	isActive := existing.IsActive
	if args.Input.IsActive != nil {
		isActive = *args.Input.IsActive
	}
	err = r.unitOfWork().InTx(ctx, func(ctx context.Context) error {
		if err := r.EventService.UpdateFoodEvent(ctx, id, u.HouseholdID, event.FoodEvent{
			Name:                   name,
			EventDate:              day,
			SlotGranularityMinutes: granularity,
			IsActive:               isActive,
		}, u.Email); err != nil {
			return err
		}
		return r.notifyMembers(ctx, u, household.KindEventUpdated, &id)
	})
	if err != nil {
		return nil, err
	}
	updated, err := r.EventService.GetFoodEventByID(ctx, id, u.HouseholdID)
	if err != nil {
		return nil, err
	}
	recipes, err := r.EventService.ListEventRecipesForEvent(ctx, id, u.HouseholdID)
	if err != nil {
		return nil, err
	}
	stepsBy, err := r.eventStepsByEventRecipe(ctx, []int64{updated.FoodEventID}, u.HouseholdID)
	if err != nil {
		return nil, err
	}
	itemsBy, err := r.eventItemsByEventRecipe(ctx, []int64{updated.FoodEventID}, u.HouseholdID)
	if err != nil {
		return nil, err
	}
	var snapshotItems []event.EventRecipeItem
	for _, its := range itemsBy {
		snapshotItems = append(snapshotItems, its...)
	}
	rc, err := loadRecipeChildren(ctx, r.childLoaders(), u.UserID, u.HouseholdID,
		distinctIDs(recipes, func(er event.EventRecipe) *int64 { return er.RecipeID }),
		distinctIDs(snapshotItems, func(it event.EventRecipeItem) *int64 { return it.ItemID }),
		distinctIDs(snapshotItems, func(it event.EventRecipeItem) *int64 { return it.IngredientID }))
	if err != nil {
		return nil, err
	}
	if err := r.mergeSnapshotUnits(ctx, rc, itemsBy); err != nil {
		return nil, err
	}
	return &foodEventResolver{ev: r.EventService, rec: r.RecipeService, up: r.UserPrefsService, inv: r.InventoryService, user: u, event: updated, as: r.allergySrc(u), recipes: recipes, rc: rc, stepsBy: stepsBy, itemsBy: itemsBy, loaded: true}, nil
}

// DeleteFoodEvent removes an event owned by the caller's household. The
// notification deep-link goes stale after deletion (SET NULL), so members
// are told about the removal but cannot navigate to the gone row.
func (r *Resolver) DeleteFoodEvent(ctx context.Context, args struct{ ID graphql.ID }) (bool, error) {
	u, err := userFromContext(ctx)
	if err != nil {
		return false, err
	}
	id, err := parseID(string(args.ID))
	if err != nil {
		return false, err
	}
	err = r.unitOfWork().InTx(ctx, func(ctx context.Context) error {
		// Prefetch so a missing or foreign event 404s before members are
		// notified — and so the deletion notice only follows a real delete.
		if _, err := r.EventService.GetFoodEventByID(ctx, id, u.HouseholdID); err != nil {
			return err
		}
		if err := r.EventService.DeleteFoodEvent(ctx, id, u.HouseholdID); err != nil {
			return err
		}
		return r.notifyMembers(ctx, u, household.KindEventDeleted, nil)
	})
	if err != nil {
		return false, err
	}
	return true, nil
}

// AddEventRecipe schedules a recipe at a serve time within an event.
// targetTime must land on the event's slot granularity boundary.
func (r *Resolver) AddEventRecipe(ctx context.Context, args struct{ Input addEventRecipeInput }) (*eventRecipeResolver, error) {
	u, err := userFromContext(ctx)
	if err != nil {
		return nil, err
	}
	foodEventID, err := parseID(string(args.Input.FoodEventID))
	if err != nil {
		return nil, err
	}
	var recipeID *int64
	if args.Input.RecipeID != nil {
		rid, err := parseID(string(*args.Input.RecipeID))
		if err != nil {
			return nil, err
		}
		if _, err := r.requireVisibleRecipe(ctx, rid, u.HouseholdID); err != nil {
			return nil, err
		}
		recipeID = &rid
	}
	if args.Input.Servings != nil && *args.Input.Servings <= 0 {
		return nil, badInputf(msgServingsPositive)
	}
	ev, err := r.EventService.GetFoodEventByID(ctx, foodEventID, u.HouseholdID)
	if err != nil {
		return nil, err
	}
	if err := checkTargetTime(ev, args.Input.TargetTime.Time); err != nil {
		return nil, err
	}
	var er event.EventRecipe
	err = r.unitOfWork().InTx(ctx, func(ctx context.Context) error {
		var err error
		er, err = r.EventService.AddEventRecipe(ctx, event.EventRecipe{
			FoodEventID: foodEventID,
			RecipeID:    recipeID,
			MealType:    args.Input.MealType,
			TargetTime:  args.Input.TargetTime.Time,
			Servings:    args.Input.Servings,
			Notes:       derefString(args.Input.Notes),
		}, u.HouseholdID, u.Email)
		if err != nil {
			return err
		}
		if err := r.snapshotRecipeContents(ctx, er, u); err != nil {
			return err
		}
		return r.notifyMembers(ctx, u, household.KindEventUpdated, &foodEventID)
	})
	if err != nil {
		return nil, err
	}
	// Re-read so base_servings (set by the snapshot freeze inside the tx)
	// is populated on the response.
	er, err = r.EventService.GetEventRecipeByID(ctx, er.EventRecipeID, u.HouseholdID)
	if err != nil {
		return nil, err
	}
	if recipeID != nil {
		// Putting a recipe on an event menu is the same "used" signal as
		// adding it to a weekly plan.
		r.recordEventAsync(u.UserID, u.Email, analytics.Event{
			EventType:  analytics.EventMenuAdd,
			EntityType: analytics.EntityRecipe,
			EntityID:   *recipeID,
		})
	}
	return &eventRecipeResolver{ev: r.EventService, rec: r.RecipeService, up: r.UserPrefsService, inv: r.InventoryService, user: u, er: er, as: r.allergySrc(u)}, nil
}

// UpdateEventRecipe modifies a recipe slot on a household event; omitted
// fields keep their current values.
func (r *Resolver) UpdateEventRecipe(ctx context.Context, args struct {
	ID    graphql.ID
	Input updateEventRecipeInput
}) (*eventRecipeResolver, error) {
	u, err := userFromContext(ctx)
	if err != nil {
		return nil, err
	}
	id, err := parseID(string(args.ID))
	if err != nil {
		return nil, err
	}
	existing, err := r.EventService.GetEventRecipeByID(ctx, id, u.HouseholdID)
	if err != nil {
		return nil, err
	}
	recipeID := existing.RecipeID
	recipeChanged := false
	if args.Input.RecipeID != nil {
		rid, err := parseID(string(*args.Input.RecipeID))
		if err != nil {
			return nil, err
		}
		if _, err := r.requireVisibleRecipe(ctx, rid, u.HouseholdID); err != nil {
			return nil, err
		}
		if existing.RecipeID == nil || *existing.RecipeID != rid {
			recipeChanged = true
		}
		recipeID = &rid
	}
	mealType := existing.MealType
	if args.Input.MealType != nil {
		mealType = *args.Input.MealType
	}
	target := existing.TargetTime
	if args.Input.TargetTime != nil {
		target = args.Input.TargetTime.Time
	}
	servings := existing.Servings
	if args.Input.Servings != nil {
		if *args.Input.Servings <= 0 {
			return nil, badInputf(msgServingsPositive)
		}
		servings = args.Input.Servings
	}
	notes := existing.Notes
	if args.Input.Notes != nil {
		notes = *args.Input.Notes
	}
	ev, err := r.EventService.GetFoodEventByID(ctx, existing.FoodEventID, u.HouseholdID)
	if err != nil {
		return nil, err
	}
	if err := checkTargetTime(ev, target); err != nil {
		return nil, err
	}
	err = r.unitOfWork().InTx(ctx, func(ctx context.Context) error {
		if err := r.EventService.UpdateEventRecipe(ctx, id, u.HouseholdID, event.EventRecipe{
			RecipeID:   recipeID,
			MealType:   mealType,
			TargetTime: target,
			Servings:   servings,
			Notes:      notes,
		}, u.Email); err != nil {
			return err
		}
		// Linking a different recipe re-materializes the snapshots from
		// the new source; edits made to the old copies are dropped.
		if recipeChanged {
			slot := event.EventRecipe{EventRecipeID: id, RecipeID: recipeID}
			if err := r.snapshotRecipeContents(ctx, slot, u); err != nil {
				return err
			}
		}
		return r.notifyMembers(ctx, u, household.KindEventUpdated, &existing.FoodEventID)
	})
	if err != nil {
		return nil, err
	}
	updated, err := r.EventService.GetEventRecipeByID(ctx, id, u.HouseholdID)
	if err != nil {
		return nil, err
	}
	return &eventRecipeResolver{ev: r.EventService, rec: r.RecipeService, up: r.UserPrefsService, inv: r.InventoryService, user: u, er: updated, as: r.allergySrc(u)}, nil
}

// RemoveEventRecipe removes a recipe slot from a household event.
func (r *Resolver) RemoveEventRecipe(ctx context.Context, args struct{ ID graphql.ID }) (bool, error) {
	u, err := userFromContext(ctx)
	if err != nil {
		return false, err
	}
	id, err := parseID(string(args.ID))
	if err != nil {
		return false, err
	}
	er, err := r.EventService.GetEventRecipeByID(ctx, id, u.HouseholdID)
	if err != nil {
		return false, err
	}
	err = r.unitOfWork().InTx(ctx, func(ctx context.Context) error {
		if err := r.EventService.DeleteEventRecipe(ctx, id, u.HouseholdID); err != nil {
			return err
		}
		return r.notifyMembers(ctx, u, household.KindEventUpdated, &er.FoodEventID)
	})
	if err != nil {
		return false, err
	}
	return true, nil
}

// AddEventRecipeStep appends a step to a slot's snapshot.
func (r *Resolver) AddEventRecipeStep(ctx context.Context, args struct {
	EventRecipeID graphql.ID
	Input         eventRecipeStepInput
}) (*eventRecipeStepResolver, error) {
	u, err := userFromContext(ctx)
	if err != nil {
		return nil, err
	}
	eventRecipeID, err := parseID(string(args.EventRecipeID))
	if err != nil {
		return nil, err
	}
	er, err := r.EventService.GetEventRecipeByID(ctx, eventRecipeID, u.HouseholdID)
	if err != nil {
		return nil, err
	}
	var st event.EventRecipeStep
	err = r.unitOfWork().InTx(ctx, func(ctx context.Context) error {
		var err error
		st, err = r.EventService.AddEventRecipeStep(ctx, event.EventRecipeStep{
			EventRecipeID:       eventRecipeID,
			Instruction:         args.Input.Instruction,
			DurationMinutes:     args.Input.DurationMinutes,
			StepType:            derefString(args.Input.StepType),
			IsPassive:           derefBool(args.Input.IsPassive),
			DependsOnStepNumber: args.Input.DependsOnStepNumber,
			Appliance:           derefString(args.Input.Appliance),
		}, u.HouseholdID, u.Email)
		if err != nil {
			return err
		}
		return r.notifyMembers(ctx, u, household.KindEventUpdated, &er.FoodEventID)
	})
	if err != nil {
		return nil, err
	}
	return &eventRecipeStepResolver{st: st}, nil
}

// UpdateEventRecipeStep edits a snapshot step; the shared recipe step it
// was copied from is untouched.
func (r *Resolver) UpdateEventRecipeStep(ctx context.Context, args struct {
	ID    graphql.ID
	Input eventRecipeStepInput
}) (*eventRecipeStepResolver, error) {
	u, err := userFromContext(ctx)
	if err != nil {
		return nil, err
	}
	id, err := parseID(string(args.ID))
	if err != nil {
		return nil, err
	}
	existing, err := r.EventService.GetEventRecipeStepByID(ctx, id, u.HouseholdID)
	if err != nil {
		return nil, err
	}
	er, err := r.EventService.GetEventRecipeByID(ctx, existing.EventRecipeID, u.HouseholdID)
	if err != nil {
		return nil, err
	}
	err = r.unitOfWork().InTx(ctx, func(ctx context.Context) error {
		if err := r.EventService.UpdateEventRecipeStep(ctx, id, u.HouseholdID, event.EventRecipeStep{
			Instruction:         args.Input.Instruction,
			DurationMinutes:     args.Input.DurationMinutes,
			StepType:            derefString(args.Input.StepType),
			IsPassive:           derefBool(args.Input.IsPassive),
			DependsOnStepNumber: args.Input.DependsOnStepNumber,
			Appliance:           derefString(args.Input.Appliance),
		}, u.Email); err != nil {
			return err
		}
		return r.notifyMembers(ctx, u, household.KindEventUpdated, &er.FoodEventID)
	})
	if err != nil {
		return nil, err
	}
	updated, err := r.EventService.GetEventRecipeStepByID(ctx, id, u.HouseholdID)
	if err != nil {
		return nil, err
	}
	return &eventRecipeStepResolver{st: updated}, nil
}

// RemoveEventRecipeStep deletes a snapshot step owned by the household.
func (r *Resolver) RemoveEventRecipeStep(ctx context.Context, args struct{ ID graphql.ID }) (bool, error) {
	u, err := userFromContext(ctx)
	if err != nil {
		return false, err
	}
	id, err := parseID(string(args.ID))
	if err != nil {
		return false, err
	}
	st, err := r.EventService.GetEventRecipeStepByID(ctx, id, u.HouseholdID)
	if err != nil {
		return false, err
	}
	er, err := r.EventService.GetEventRecipeByID(ctx, st.EventRecipeID, u.HouseholdID)
	if err != nil {
		return false, err
	}
	err = r.unitOfWork().InTx(ctx, func(ctx context.Context) error {
		if err := r.EventService.DeleteEventRecipeStep(ctx, id, u.HouseholdID); err != nil {
			return err
		}
		return r.notifyMembers(ctx, u, household.KindEventUpdated, &er.FoodEventID)
	})
	if err != nil {
		return false, err
	}
	return true, nil
}

// AddEventRecipeItem appends an ingredient to a slot's snapshot.
func (r *Resolver) AddEventRecipeItem(ctx context.Context, args struct {
	EventRecipeID graphql.ID
	Input         eventRecipeItemInput
}) (*eventRecipeItemResolver, error) {
	u, err := userFromContext(ctx)
	if err != nil {
		return nil, err
	}
	eventRecipeID, err := parseID(string(args.EventRecipeID))
	if err != nil {
		return nil, err
	}
	er, err := r.EventService.GetEventRecipeByID(ctx, eventRecipeID, u.HouseholdID)
	if err != nil {
		return nil, err
	}
	item, err := r.eventRecipeItemFromInput(ctx, args.Input)
	if err != nil {
		return nil, err
	}
	item.EventRecipeID = eventRecipeID
	var out event.EventRecipeItem
	err = r.unitOfWork().InTx(ctx, func(ctx context.Context) error {
		var err error
		out, err = r.EventService.AddEventRecipeItem(ctx, item, u.HouseholdID, u.Email)
		if err != nil {
			return err
		}
		return r.notifyMembers(ctx, u, household.KindEventUpdated, &er.FoodEventID)
	})
	if err != nil {
		return nil, err
	}
	return &eventRecipeItemResolver{inv: r.InventoryService, it: out, scale: er.ScalingFactor(), as: r.allergySrc(u)}, nil
}

// UpdateEventRecipeItem edits a snapshot ingredient; the shared recipe
// item it was copied from is untouched.
func (r *Resolver) UpdateEventRecipeItem(ctx context.Context, args struct {
	ID    graphql.ID
	Input eventRecipeItemInput
}) (*eventRecipeItemResolver, error) {
	u, err := userFromContext(ctx)
	if err != nil {
		return nil, err
	}
	id, err := parseID(string(args.ID))
	if err != nil {
		return nil, err
	}
	existing, err := r.EventService.GetEventRecipeItemByID(ctx, id, u.HouseholdID)
	if err != nil {
		return nil, err
	}
	er, err := r.EventService.GetEventRecipeByID(ctx, existing.EventRecipeID, u.HouseholdID)
	if err != nil {
		return nil, err
	}
	item, err := r.eventRecipeItemFromInput(ctx, args.Input)
	if err != nil {
		return nil, err
	}
	err = r.unitOfWork().InTx(ctx, func(ctx context.Context) error {
		if err := r.EventService.UpdateEventRecipeItem(ctx, id, u.HouseholdID, item, u.Email); err != nil {
			return err
		}
		return r.notifyMembers(ctx, u, household.KindEventUpdated, &er.FoodEventID)
	})
	if err != nil {
		return nil, err
	}
	updated, err := r.EventService.GetEventRecipeItemByID(ctx, id, u.HouseholdID)
	if err != nil {
		return nil, err
	}
	return &eventRecipeItemResolver{inv: r.InventoryService, it: updated, scale: er.ScalingFactor(), as: r.allergySrc(u)}, nil
}

// RemoveEventRecipeItem deletes a snapshot ingredient owned by the
// household.
func (r *Resolver) RemoveEventRecipeItem(ctx context.Context, args struct{ ID graphql.ID }) (bool, error) {
	u, err := userFromContext(ctx)
	if err != nil {
		return false, err
	}
	id, err := parseID(string(args.ID))
	if err != nil {
		return false, err
	}
	existing, err := r.EventService.GetEventRecipeItemByID(ctx, id, u.HouseholdID)
	if err != nil {
		return false, err
	}
	er, err := r.EventService.GetEventRecipeByID(ctx, existing.EventRecipeID, u.HouseholdID)
	if err != nil {
		return false, err
	}
	err = r.unitOfWork().InTx(ctx, func(ctx context.Context) error {
		if err := r.EventService.DeleteEventRecipeItem(ctx, id, u.HouseholdID); err != nil {
			return err
		}
		return r.notifyMembers(ctx, u, household.KindEventUpdated, &er.FoodEventID)
	})
	if err != nil {
		return false, err
	}
	return true, nil
}

// SyncEventRecipe re-copies the linked recipe's steps, ingredients, and
// base servings over the slot's snapshots. Slot-specific edits are
// intentionally discarded.
func (r *Resolver) SyncEventRecipe(ctx context.Context, args struct {
	EventRecipeID graphql.ID
}) (*eventRecipeResolver, error) {
	u, err := userFromContext(ctx)
	if err != nil {
		return nil, err
	}
	eventRecipeID, err := parseID(string(args.EventRecipeID))
	if err != nil {
		return nil, err
	}
	er, err := r.EventService.GetEventRecipeByID(ctx, eventRecipeID, u.HouseholdID)
	if err != nil {
		return nil, err
	}
	if er.RecipeID == nil {
		return nil, badInputf("eventRecipe %d has no linked recipe to sync from", eventRecipeID)
	}
	err = r.unitOfWork().InTx(ctx, func(ctx context.Context) error {
		if err := r.snapshotRecipeContents(ctx, er, u); err != nil {
			return err
		}
		return r.notifyMembers(ctx, u, household.KindEventUpdated, &er.FoodEventID)
	})
	if err != nil {
		return nil, err
	}
	// Re-read so the synced base_servings is populated on the response.
	er, err = r.EventService.GetEventRecipeByID(ctx, er.EventRecipeID, u.HouseholdID)
	if err != nil {
		return nil, err
	}
	return &eventRecipeResolver{ev: r.EventService, rec: r.RecipeService, up: r.UserPrefsService, inv: r.InventoryService, user: u, er: er, as: r.allergySrc(u)}, nil
}

// snapshotRecipeContents materializes the slot's step and ingredient
// snapshots from its linked recipe inside the caller's transaction, and
// freezes the recipe's servings as base_servings — the denominator the
// UI uses to scale quantities for the slot's requested servings. A slot
// with no linked recipe has nothing to copy and is left as-is.
func (r *Resolver) snapshotRecipeContents(ctx context.Context, er event.EventRecipe, u currentuser.User) error {
	if er.RecipeID == nil {
		return nil
	}
	rec, err := r.RecipeService.GetRecipeByID(ctx, *er.RecipeID)
	if err != nil {
		return err
	}
	// The link-time guards keep slots pointed at visible recipes, but this
	// re-read path copies content across trust boundaries — enforce the
	// rule again rather than trusting the invariant.
	if !recipeVisibleTo(rec, u.HouseholdID) {
		return errRecipeInvisible()
	}
	delta, err := r.RecipeService.GetRecipeDelta(ctx, *er.RecipeID, u.HouseholdID)
	if err != nil {
		return err
	}
	steps, err := r.RecipeService.ListRecipeStepsByRecipes(ctx, []int64{*er.RecipeID})
	if err != nil {
		return err
	}
	steps = recipe.ApplyDelta(nil, steps, delta).Steps
	snap := make([]event.EventRecipeStep, len(steps))
	for i, s := range steps {
		snap[i] = event.EventRecipeStep{
			StepNumber:          s.StepNumber,
			Instruction:         s.Instruction,
			DurationMinutes:     s.DurationMinutes,
			StepType:            s.StepType,
			IsPassive:           s.IsPassive,
			DependsOnStepNumber: s.DependsOnStepNumber,
			Appliance:           s.Appliance,
		}
	}
	if err := r.EventService.ReplaceEventRecipeSteps(ctx, er.EventRecipeID, u.HouseholdID, snap, u.Email); err != nil {
		return err
	}
	items, err := r.RecipeService.ListRecipeItemsByRecipes(ctx, []int64{*er.RecipeID})
	if err != nil {
		return err
	}
	items = recipe.ApplyDelta(items, nil, delta).Items
	snapItems := make([]event.EventRecipeItem, len(items))
	for i, it := range items {
		snapItems[i] = event.EventRecipeItem{
			ItemID:       it.ItemID,
			IngredientID: it.IngredientID,
			Quantity:     it.Quantity,
			UnitID:       it.UnitID,
			SectionName:  it.SectionName,
			DisplayOrder: it.DisplayOrder,
			Notes:        it.Notes,
			IsOptional:   it.IsOptional,
		}
	}
	return r.EventService.ReplaceEventRecipeItems(ctx, er.EventRecipeID, u.HouseholdID, snapItems, rec.Servings, u.Email)
}

// notifyMembers fans an event notification out to every household member
// except the actor, inside the caller's transaction.
func (r *Resolver) notifyMembers(ctx context.Context, u currentuser.User, kind household.NotificationKind, foodEventID *int64) error {
	members, err := r.IdentityService.ListUsersByHousehold(ctx, u.HouseholdID)
	if err != nil {
		return err
	}
	var others []int64
	for _, m := range members {
		if m.UserID != u.UserID {
			others = append(others, m.UserID)
		}
	}
	return r.notifyEvent(ctx, others, kind, u.HouseholdID, u.UserID, nil, foodEventID)
}

// checkedGranularity validates the 15/30-minute slot boundary.
func checkedGranularity(v *int32) (int16, error) {
	g := int32(15)
	if v != nil {
		g = *v
	}
	if g != 15 && g != 30 {
		return 0, badInputf("slotGranularityMinutes must be 15 or 30")
	}
	//nolint:gosec // bounded above to 15/30.
	return int16(g), nil
}

// checkTargetTime rejects serve times that do not fall on the event's
// granularity boundary or its date.
func checkTargetTime(ev event.FoodEvent, t time.Time) error {
	if t.Format(time.DateOnly) != ev.EventDate.Format(time.DateOnly) {
		return badInputf("targetTime must fall on the event date %s", ev.EventDate.Format(time.DateOnly))
	}
	if ev.SlotGranularityMinutes > 0 && t.Minute()%int(ev.SlotGranularityMinutes) != 0 {
		return badInputf("targetTime must fall on a %d-minute boundary", ev.SlotGranularityMinutes)
	}
	return nil
}

// checkedName rejects blank event names.
func checkedName(s, field string) (string, error) {
	if s == "" {
		return "", badInputf("%s must not be empty", field)
	}
	return s, nil
}

// foodEventResolver resolves FoodEvent fields. When loaded is true the
// recipes list was preloaded (single-event and page paths) and is served
// without a query per row — even when empty.
type foodEventResolver struct {
	ev      EventService
	rec     RecipeService
	up      UserPrefsService
	inv     ItemReader
	user    currentuser.User
	event   event.FoodEvent
	recipes []event.EventRecipe
	rc      *recipeChildren
	as      *allergySource
	stepsBy map[int64][]event.EventRecipeStep
	itemsBy map[int64][]event.EventRecipeItem
	loaded  bool
}

func (r *foodEventResolver) ID() graphql.ID {
	return graphql.ID(strconv.FormatInt(r.event.FoodEventID, 10))
}

func (r *foodEventResolver) Name() string { return r.event.Name }

func (r *foodEventResolver) EventDate() string { return r.event.EventDate.Format(time.DateOnly) }

func (r *foodEventResolver) SlotGranularityMinutes() int32 {
	return int32(r.event.SlotGranularityMinutes)
}

func (r *foodEventResolver) IsActive() bool { return r.event.IsActive }

func (r *foodEventResolver) Recipes(ctx context.Context) ([]*eventRecipeResolver, error) {
	var recipes []event.EventRecipe
	if r.loaded {
		recipes = r.recipes
	} else {
		var err error
		recipes, err = r.ev.ListEventRecipesForEvent(ctx, r.event.FoodEventID, r.user.HouseholdID)
		if err != nil {
			return nil, err
		}
	}
	out := make([]*eventRecipeResolver, len(recipes))
	for i := range recipes {
		out[i] = &eventRecipeResolver{ev: r.ev, rec: r.rec, up: r.up, inv: r.inv, user: r.user, er: recipes[i], rc: r.rc, steps: r.stepsBy[recipes[i].EventRecipeID], stepsLoaded: r.stepsBy != nil, items: r.itemsBy[recipes[i].EventRecipeID], itemsLoaded: r.itemsBy != nil, as: firstSource(asOfRecipeChildren(r.rc), r.as)}
	}
	return out, nil
}

// eventRecipeResolver resolves EventRecipe fields. steps holds the slot's
// snapshot when it was batch-loaded with the parent event; otherwise the
// Steps field loads it lazily.
type eventRecipeResolver struct {
	ev          EventService
	rec         RecipeService
	up          UserPrefsService
	inv         ItemReader
	user        currentuser.User
	er          event.EventRecipe
	rc          *recipeChildren
	as          *allergySource
	steps       []event.EventRecipeStep
	stepsLoaded bool
	items       []event.EventRecipeItem
	itemsLoaded bool
}

func (r *eventRecipeResolver) ID() graphql.ID {
	return graphql.ID(strconv.FormatInt(r.er.EventRecipeID, 10))
}

func (r *eventRecipeResolver) MealType() string { return r.er.MealType }

func (r *eventRecipeResolver) TargetTime() graphql.Time { return graphqlTime(r.er.TargetTime) }

func (r *eventRecipeResolver) Servings() *int32 { return r.er.Servings }

// BaseServings is the recipe's servings frozen at link time — the
// scaling denominator. Nil for free-form slots or recipes without a
// serving count.
func (r *eventRecipeResolver) BaseServings() *int32 { return r.er.BaseServings }

// ScalingFactor is servings ÷ baseServings, or 1 when scaling does not
// apply — the multiplier applied to snapshot item quantities.
func (r *eventRecipeResolver) ScalingFactor() float64 { return r.er.ScalingFactor() }

func (r *eventRecipeResolver) Notes() *string { return nilIfEmpty(r.er.Notes) }

// Items returns the slot's ingredient snapshot with quantities already
// scaled by ScalingFactor — preloaded with the event, or lazily when the
// resolver was built outside the preload paths.
func (r *eventRecipeResolver) Items(ctx context.Context) ([]*eventRecipeItemResolver, error) {
	items := r.items
	if !r.itemsLoaded {
		var err error
		items, err = r.ev.ListEventRecipeItems(ctx, r.er.EventRecipeID, r.user.HouseholdID)
		if err != nil {
			return nil, err
		}
	}
	scale := r.er.ScalingFactor()
	out := make([]*eventRecipeItemResolver, len(items))
	for i := range items {
		out[i] = &eventRecipeItemResolver{inv: r.inv, it: items[i], scale: scale, rc: r.rc, as: firstSource(asOfRecipeChildren(r.rc), r.as)}
	}
	return out, nil
}

// eventRecipeItems returns the slot's snapshot items, preloaded or lazily.
func (r *eventRecipeResolver) eventRecipeItems(ctx context.Context) ([]event.EventRecipeItem, error) {
	if r.itemsLoaded {
		return r.items, nil
	}
	return r.ev.ListEventRecipeItems(ctx, r.er.EventRecipeID, r.user.HouseholdID)
}

// allergenSet unions the snapshot items' resolved flags — event slots
// warn on what they will actually cook, snapshot edits included.
func (r *eventRecipeResolver) allergenSet(ctx context.Context) (*allergyContext, map[int64]string, error) {
	items, err := r.eventRecipeItems(ctx)
	if err != nil {
		return nil, nil, err
	}
	var ac *allergyContext
	if r.rc != nil && r.rc.itemChildren != nil && r.rc.itemChildren.ac != nil {
		ac = r.rc.itemChildren.ac
	} else {
		var ingredientIDs, itemIDs []int64
		for _, it := range items {
			if it.IngredientID != nil {
				ingredientIDs = append(ingredientIDs, *it.IngredientID)
			}
			if it.ItemID != nil {
				itemIDs = append(itemIDs, *it.ItemID)
			}
		}
		ac, err = lazyAllergenCtx(ctx, r.as, ingredientIDs, itemIDs)
		if err != nil {
			return nil, nil, err
		}
	}
	set := make(map[int64]string)
	for _, it := range items {
		ac.addInto(set, it.IngredientID, it.ItemID)
	}
	return ac, set, nil
}

// Allergens resolves the union of the snapshot items' allergen flags.
func (r *eventRecipeResolver) Allergens(ctx context.Context) ([]*allergenFlagResolver, error) {
	ac, set, err := r.allergenSet(ctx)
	if err != nil {
		return nil, err
	}
	return ac.flagResolvers(set), nil
}

// AllergyWarnings resolves which household members conflict with this
// slot's contents.
func (r *eventRecipeResolver) AllergyWarnings(ctx context.Context) ([]*allergyWarningResolver, error) {
	ac, set, err := r.allergenSet(ctx)
	if err != nil {
		return nil, err
	}
	return ac.warningResolvers(set), nil
}

// Steps returns the slot's snapshot steps — preloaded with the event, or
// lazily when the resolver was built outside the preload paths.
func (r *eventRecipeResolver) Steps(ctx context.Context) ([]*eventRecipeStepResolver, error) {
	steps := r.steps
	if !r.stepsLoaded {
		var err error
		steps, err = r.ev.ListEventRecipeSteps(ctx, r.er.EventRecipeID, r.user.HouseholdID)
		if err != nil {
			return nil, err
		}
	}
	out := make([]*eventRecipeStepResolver, len(steps))
	for i := range steps {
		out[i] = &eventRecipeStepResolver{st: steps[i]}
	}
	return out, nil
}

func (r *eventRecipeResolver) Recipe(ctx context.Context) (*recipeResolver, error) {
	if r.er.RecipeID == nil {
		return nil, nil
	}
	if r.rc != nil {
		rec, ok := r.rc.recipes[*r.er.RecipeID]
		if !ok {
			return nil, nil
		}
		return &recipeResolver{inv: r.inv, rec: r.rec, up: r.up, user: r.user, recipe: rec, rc: r.rc, as: firstSource(asOfRecipeChildren(r.rc), r.as)}, nil
	}
	rec, err := r.rec.GetRecipeByID(ctx, *r.er.RecipeID)
	if err != nil {
		return nil, err
	}
	return &recipeResolver{inv: r.inv, rec: r.rec, up: r.up, user: r.user, recipe: rec, as: r.as}, nil
}

// eventStepsByEventRecipe batch-loads snapshot steps for every slot of
// the given events and groups them by event_recipe_id.
func (r *Resolver) eventStepsByEventRecipe(ctx context.Context, foodEventIDs []int64, householdID int64) (map[int64][]event.EventRecipeStep, error) {
	stepsBy := make(map[int64][]event.EventRecipeStep)
	if len(foodEventIDs) == 0 {
		return stepsBy, nil
	}
	steps, err := r.EventService.ListEventRecipeStepsForEvents(ctx, foodEventIDs, householdID)
	if err != nil {
		return nil, err
	}
	for _, st := range steps {
		stepsBy[st.EventRecipeID] = append(stepsBy[st.EventRecipeID], st)
	}
	return stepsBy, nil
}

// eventItemsByEventRecipe batch-loads ingredient snapshots for every
// slot of the given events and groups them by event_recipe_id.
func (r *Resolver) eventItemsByEventRecipe(ctx context.Context, foodEventIDs []int64, householdID int64) (map[int64][]event.EventRecipeItem, error) {
	itemsBy := make(map[int64][]event.EventRecipeItem)
	if len(foodEventIDs) == 0 {
		return itemsBy, nil
	}
	items, err := r.EventService.ListEventRecipeItemsForEvents(ctx, foodEventIDs, householdID)
	if err != nil {
		return nil, err
	}
	for _, it := range items {
		itemsBy[it.EventRecipeID] = append(itemsBy[it.EventRecipeID], it)
	}
	return itemsBy, nil
}

// mergeSnapshotUnits folds the unit IDs carried by event recipe item
// snapshot rows into rc.units — loadRecipeChildren only covers recipe-line
// and delta units, so without this the snapshot lines' Unit field would
// lazy-load per row.
func (r *Resolver) mergeSnapshotUnits(ctx context.Context, rc *recipeChildren, itemsBy map[int64][]event.EventRecipeItem) error {
	if rc == nil || rc.itemChildren == nil {
		return nil
	}
	set := make(map[int64]bool)
	for _, items := range itemsBy {
		for _, it := range items {
			set[it.UnitID] = true
		}
	}
	units, err := loadUnits(ctx, r.InventoryService, sortedIDs(set))
	if err != nil {
		return err
	}
	if rc.units == nil {
		rc.units = units
		return nil
	}
	for id, u := range units {
		rc.units[id] = u
	}
	return nil
}

// foodEventPageResolver resolves FoodEventPage.
type foodEventPageResolver struct {
	ev             EventService
	rec            RecipeService
	up             UserPrefsService
	inv            ItemReader
	user           currentuser.User
	events         []event.FoodEvent
	recipesByEvent map[int64][]event.EventRecipe
	rc             *recipeChildren
	as             *allergySource
	stepsBy        map[int64][]event.EventRecipeStep
	itemsBy        map[int64][]event.EventRecipeItem
	page           int32
	pageSize       int32
	total          int32
}

func (r *foodEventPageResolver) Items() []*foodEventResolver {
	out := make([]*foodEventResolver, len(r.events))
	for i := range r.events {
		out[i] = &foodEventResolver{ev: r.ev, rec: r.rec, up: r.up, inv: r.inv, user: r.user, event: r.events[i], as: r.as, recipes: r.recipesByEvent[r.events[i].FoodEventID], rc: r.rc, stepsBy: r.stepsBy, itemsBy: r.itemsBy, loaded: true}
	}
	return out
}

func (r *foodEventPageResolver) PageInfo() *pageInfoResolver {
	return &pageInfoResolver{page: r.page, pageSize: r.pageSize, total: r.total}
}

type createFoodEventInput struct {
	Name                   string
	EventDate              string
	SlotGranularityMinutes *int32
}

type updateFoodEventInput struct {
	Name                   *string
	EventDate              *string
	SlotGranularityMinutes *int32
	IsActive               *bool
}

type addEventRecipeInput struct {
	FoodEventID graphql.ID
	RecipeID    *graphql.ID
	MealType    string
	TargetTime  graphql.Time
	Servings    *int32
	Notes       *string
}

type updateEventRecipeInput struct {
	RecipeID   *graphql.ID
	MealType   *string
	TargetTime *graphql.Time
	Servings   *int32
	Notes      *string
}

// eventTimelineResolver resolves the computed EventTimeline.
type eventTimelineResolver struct {
	tl event.Timeline
}

func (r *eventTimelineResolver) FoodEventID() graphql.ID {
	return graphql.ID(strconv.FormatInt(r.tl.FoodEventID, 10))
}

func (r *eventTimelineResolver) Warnings() []string { return r.tl.Warnings }

func (r *eventTimelineResolver) Recipes() []*eventTimelineRecipeResolver {
	out := make([]*eventTimelineRecipeResolver, len(r.tl.Recipes))
	for i := range r.tl.Recipes {
		out[i] = &eventTimelineRecipeResolver{rt: r.tl.Recipes[i]}
	}
	return out
}

// eventTimelineRecipeResolver resolves EventTimelineRecipe.
type eventTimelineRecipeResolver struct {
	rt event.RecipeTimeline
}

func (r *eventTimelineRecipeResolver) EventRecipeID() graphql.ID {
	return graphql.ID(strconv.FormatInt(r.rt.EventRecipeID, 10))
}

func (r *eventTimelineRecipeResolver) Name() string { return r.rt.Name }

func (r *eventTimelineRecipeResolver) TargetTime() graphql.Time {
	return graphqlTime(r.rt.TargetTime)
}

func (r *eventTimelineRecipeResolver) Servings() *int32 { return r.rt.Servings }

func (r *eventTimelineRecipeResolver) BaseServings() *int32 { return r.rt.BaseServings }

func (r *eventTimelineRecipeResolver) StartBy() *graphql.Time {
	if r.rt.StartBy == nil {
		return nil
	}
	return timeToGraphQL(r.rt.StartBy)
}

func (r *eventTimelineRecipeResolver) Unschedulable() bool { return r.rt.Unschedulable }

func (r *eventTimelineRecipeResolver) Warnings() []string { return r.rt.Warnings }

func (r *eventTimelineRecipeResolver) Steps() []*timelineStepResolver {
	out := make([]*timelineStepResolver, len(r.rt.Steps))
	for i := range r.rt.Steps {
		out[i] = &timelineStepResolver{st: r.rt.Steps[i]}
	}
	return out
}

// timelineStepResolver resolves TimelineStep.
type timelineStepResolver struct {
	st event.ScheduledStep
}

func (r *timelineStepResolver) StepNumber() int32 { return r.st.StepNumber }

func (r *timelineStepResolver) Instruction() string { return r.st.Instruction }

func (r *timelineStepResolver) StepType() *string { return nilIfEmpty(r.st.StepType) }

func (r *timelineStepResolver) IsPassive() bool { return r.st.IsPassive }

func (r *timelineStepResolver) Appliance() *string { return nilIfEmpty(r.st.Appliance) }

func (r *timelineStepResolver) DurationMinutes() *int32 { return r.st.DurationMinute }

func (r *timelineStepResolver) ScheduledMinutes() int32 { return r.st.ScheduledMinutes }

func (r *timelineStepResolver) Estimated() bool { return r.st.Estimated }

func (r *timelineStepResolver) StartTime() graphql.Time {
	return graphqlTime(r.st.Start)
}

func (r *timelineStepResolver) EndTime() graphql.Time {
	return graphqlTime(r.st.End)
}

func (r *timelineStepResolver) Conflicts() []string { return r.st.Conflicts }

// eventRecipeStepResolver resolves EventRecipeStep.
type eventRecipeStepResolver struct {
	st event.EventRecipeStep
}

func (r *eventRecipeStepResolver) ID() graphql.ID {
	return graphql.ID(strconv.FormatInt(r.st.EventRecipeStepID, 10))
}

func (r *eventRecipeStepResolver) StepNumber() int32 { return r.st.StepNumber }

func (r *eventRecipeStepResolver) Instruction() string { return r.st.Instruction }

func (r *eventRecipeStepResolver) DurationMinutes() *int32 { return r.st.DurationMinutes }

func (r *eventRecipeStepResolver) StepType() *string { return nilIfEmpty(r.st.StepType) }

func (r *eventRecipeStepResolver) IsPassive() bool { return r.st.IsPassive }

func (r *eventRecipeStepResolver) DependsOnStepNumber() *int32 { return r.st.DependsOnStepNumber }

func (r *eventRecipeStepResolver) Appliance() *string { return nilIfEmpty(r.st.Appliance) }

type eventRecipeStepInput struct {
	Instruction         string
	DurationMinutes     *int32
	StepType            *string
	IsPassive           *bool
	DependsOnStepNumber *int32
	Appliance           *string
}

// eventRecipeItemResolver resolves an EventRecipeItem. Quantity is
// reported scaled by the slot's factor; BaseQuantity is the raw
// per-base-servings amount stored on the snapshot.
// eventRecipeItemResolver resolves EventRecipeItem fields. rc carries the
// batch-loaded item/ingredient/unit maps when the resolver was built on an
// event preload path; a nil rc falls back to lazy service calls.
type eventRecipeItemResolver struct {
	inv   ItemReader
	it    event.EventRecipeItem
	scale float64
	rc    *recipeChildren
	as    *allergySource
}

func (r *eventRecipeItemResolver) ID() graphql.ID {
	return graphql.ID(strconv.FormatInt(r.it.EventRecipeItemID, 10))
}

func (r *eventRecipeItemResolver) Item(ctx context.Context) (*itemResolver, error) {
	if r.it.ItemID == nil {
		return nil, nil
	}
	if r.rc != nil {
		it, ok := r.rc.items[*r.it.ItemID]
		if !ok {
			return nil, nil
		}
		return &itemResolver{inv: r.inv, it: it, ch: r.rc.itemChildren, as: firstSource(asOfRecipeChildren(r.rc), r.as)}, nil
	}
	slog.Default().Warn("eventRecipeItem.item missed preload; lazy-loading", "item_id", *r.it.ItemID)
	it, err := r.inv.GetItemByID(ctx, *r.it.ItemID)
	if err != nil {
		return nil, err
	}
	return &itemResolver{inv: r.inv, it: it, as: r.as}, nil
}

func (r *eventRecipeItemResolver) Ingredient(ctx context.Context) (*ingredientResolver, error) {
	if r.it.IngredientID == nil {
		return nil, nil
	}
	if r.rc != nil {
		in, ok := r.rc.ingredients[*r.it.IngredientID]
		if !ok {
			return nil, nil
		}
		return &ingredientResolver{inv: r.inv, in: in, as: firstSource(asOfRecipeChildren(r.rc), r.as), ac: acOfRecipeChildren(r.rc)}, nil
	}
	slog.Default().Warn("eventRecipeItem.ingredient missed preload; lazy-loading", "ingredient_id", *r.it.IngredientID)
	in, err := r.inv.GetIngredientByID(ctx, *r.it.IngredientID)
	if err != nil {
		return nil, err
	}
	return &ingredientResolver{inv: r.inv, in: in, as: r.as}, nil
}

func (r *eventRecipeItemResolver) Quantity() float64 { return r.it.Quantity * r.scale }

func (r *eventRecipeItemResolver) BaseQuantity() float64 { return r.it.Quantity }

func (r *eventRecipeItemResolver) Unit(ctx context.Context) (string, error) {
	var units map[int64]inventory.Unit
	if r.rc != nil {
		units = r.rc.units
	}
	return unitName(ctx, r.inv, units, r.it.UnitID)
}

func (r *eventRecipeItemResolver) Section() *string { return nilIfEmpty(r.it.SectionName) }

func (r *eventRecipeItemResolver) DisplayOrder() int32 { return r.it.DisplayOrder }

func (r *eventRecipeItemResolver) Notes() *string { return nilIfEmpty(r.it.Notes) }

func (r *eventRecipeItemResolver) IsOptional() bool { return r.it.IsOptional }

type eventRecipeItemInput struct {
	ItemID       *graphql.ID
	IngredientID *graphql.ID
	Quantity     float64
	Unit         string
	Section      *string
	DisplayOrder *int32
	Notes        *string
	IsOptional   *bool
}

// eventRecipeItemFromInput maps the input and resolves the unit name
// through the shared unit catalog, like recipe items do.
func (r *Resolver) eventRecipeItemFromInput(ctx context.Context, in eventRecipeItemInput) (event.EventRecipeItem, error) {
	itemID, err := optionalID(in.ItemID)
	if err != nil {
		return event.EventRecipeItem{}, err
	}
	unitID, err := resolveUnitID(ctx, r.InventoryService, in.Unit)
	if err != nil {
		return event.EventRecipeItem{}, err
	}
	var ingredientID *int64
	if in.IngredientID != nil {
		v, err := parseID(string(*in.IngredientID))
		if err != nil {
			return event.EventRecipeItem{}, err
		}
		ingredientID = &v
	}
	if itemID == nil && ingredientID == nil {
		return event.EventRecipeItem{}, badInputf("event recipe item requires itemId or ingredientId")
	}
	// Brand-only input: fill in the linked ingredient so the snapshot row
	// participates in ingredient-keyed flows downstream.
	if ingredientID == nil {
		u, ok := currentuser.FromContext(ctx)
		if !ok {
			return event.EventRecipeItem{}, errUnauthenticated()
		}
		resolved, err := r.InventoryService.ResolveItemIngredient(ctx, u.HouseholdID, *itemID)
		if err != nil {
			return event.EventRecipeItem{}, err
		}
		ingredientID = resolved
	}
	if in.Quantity <= 0 {
		return event.EventRecipeItem{}, badInputf("quantity must be positive")
	}
	var displayOrder int32
	if in.DisplayOrder != nil {
		displayOrder = *in.DisplayOrder
	}
	return event.EventRecipeItem{
		ItemID:       itemID,
		IngredientID: ingredientID,
		Quantity:     in.Quantity,
		UnitID:       unitID,
		SectionName:  derefString(in.Section),
		DisplayOrder: displayOrder,
		Notes:        derefString(in.Notes),
		IsOptional:   derefBool(in.IsOptional),
	}, nil
}
