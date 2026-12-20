-- name: CreateHousehold :one
INSERT INTO household.households (created_by)
VALUES ($1)
RETURNING *;

-- name: GetHouseholdByID :one
SELECT *
FROM household.households
WHERE household_id = $1;

-- name: CreateInvite :one
INSERT INTO household.invites (from_user_id, to_user_id, household_id, created_by)
VALUES ($1, $2, $3, $4)
RETURNING *;

-- name: GetInviteByID :one
SELECT *
FROM household.invites
WHERE invite_id = $1;

-- name: ListPendingInvitesForUser :many
SELECT *
FROM household.invites
WHERE to_user_id = $1
  AND status = 'pending'
ORDER BY created_at DESC;

-- name: ListSentInvitesForUser :many
-- Sent invites scope to a household (the caller's active one); the
-- received-invite list (ListPendingInvitesForUser) stays unscoped.
SELECT *
FROM household.invites
WHERE from_user_id = $1
  AND household_id = $2
  AND status = 'pending'
ORDER BY created_at DESC;

-- name: TransitionInvite :one
-- Status-guarded: only a pending invite can transition, so a concurrent
-- accept/decline/cancel loses with zero rows instead of a lost update.
UPDATE household.invites
SET status     = $2,
    updated_by = $3,
    updated_at = now()
WHERE invite_id = $1
  AND status = 'pending'
RETURNING *;

-- name: RenameHousehold :one
UPDATE household.households
SET name       = $2,
    updated_by = $3,
    updated_at = now()
WHERE household_id = $1
RETURNING *;

-- name: GetHouseholdByIDForUpdate :one
-- Row lock: serialize member-count checks and membership transitions for
-- concurrent accept/leave/remove operations against the same household.
SELECT *
FROM household.households
WHERE household_id = $1
FOR UPDATE;

-- name: CreateNotification :one
INSERT INTO household.notifications
    (user_id, household_id, kind, actor_user_id, invite_id, food_event_id)
VALUES ($1, sqlc.narg(household_id), sqlc.arg(kind), sqlc.narg(actor_user_id), sqlc.narg(invite_id), sqlc.narg(food_event_id))
RETURNING *;

-- name: CreateRecipeNotification :one
-- Event-driven moderation notices carry server-composed text plus the recipe
-- deep-link, unlike the bare invite/event rows.
INSERT INTO household.notifications
    (user_id, household_id, kind, actor_user_id, recipe_id, title, body)
VALUES ($1, sqlc.narg(household_id), sqlc.arg(kind), sqlc.narg(actor_user_id), sqlc.narg(recipe_id), sqlc.narg(title), sqlc.narg(body))
RETURNING *;

-- name: PruneReadNotifications :exec
-- Retention: keep at most the 100 most recent read notifications per user;
-- called inside the same transaction as CreateNotification.
DELETE FROM household.notifications n
WHERE n.user_id = $1
  AND n.read_at IS NOT NULL
  AND n.notification_id NOT IN (
      SELECT k.notification_id
      FROM household.notifications k
      WHERE k.user_id = $1
        AND k.read_at IS NOT NULL
      ORDER BY k.created_at DESC
      LIMIT 100
  );

-- name: ListNotificationsForUser :many
-- Feeds scope to the active household (LEN-26); notifications without a
-- household_id are user-global and still show.
SELECT *
FROM household.notifications
WHERE user_id = $1
  AND (household_id IS NULL OR household_id = $2)
ORDER BY created_at DESC
LIMIT $3;

-- name: CountUnreadNotifications :one
SELECT count(*)
FROM household.notifications
WHERE user_id = $1
  AND read_at IS NULL
  AND (household_id IS NULL OR household_id = $2);

-- name: MarkAllNotificationsRead :execrows
UPDATE household.notifications
SET read_at = now()
WHERE user_id = $1
  AND read_at IS NULL
  AND (household_id IS NULL OR household_id = $2);

-- name: MarkNotificationRead :execrows
-- Single-row read: same scoping as the mark-all sweep — the row must
-- belong to the caller and to their active household (or be user-global).
UPDATE household.notifications
SET read_at = now()
WHERE notification_id = $1
  AND user_id = $2
  AND read_at IS NULL
  AND (household_id IS NULL OR household_id = $3);

-- name: CancelPendingInvitesFrom :many
-- Leave/remove cleanup: pending invites a departing member sent for that
-- household are cancelled so they can no longer be accepted against a
-- household the sender no longer belongs to.
UPDATE household.invites
SET status     = 'cancelled',
    updated_by = $3,
    updated_at = now()
WHERE from_user_id = $1
  AND household_id = $2
  AND status = 'pending'
RETURNING *;

-- name: CancelPendingInvitesTo :many
-- Leave/remove cleanup: pending invites addressed to the departing member
-- are cancelled so a second admin's stale invite can't let a removed
-- member rejoin (the pending-unique index keys (from,to), so invites from
-- other members survive a from-only cancellation).
UPDATE household.invites
SET status     = 'cancelled',
    updated_by = $3,
    updated_at = now()
WHERE to_user_id = $1
  AND household_id = $2
  AND status = 'pending'
RETURNING *;

-- name: InsertPushDelivery :execresult
-- Outbox row for the push channel — written in the same transaction as
-- the feed notification (or instead of it when push-only is enabled).
-- Event-driven rows carry no dedup_key; NULLs never conflict.
INSERT INTO household.push_delivery
    (user_id, kind, household_id, actor_user_id, invite_id, food_event_id)
VALUES ($1, $2, sqlc.narg(household_id), sqlc.narg(actor_user_id), sqlc.narg(invite_id), sqlc.narg(food_event_id));

-- ---------- membership (LEN-26) ----------

-- name: GetMembership :one
SELECT *
FROM household.household_member
WHERE household_id = $1
  AND user_id = $2;

-- name: ListMembersByHousehold :many
SELECT *
FROM household.household_member
WHERE household_id = $1
ORDER BY created_at;

-- name: ListMembershipsByUser :many
SELECT *
FROM household.household_member
WHERE user_id = $1
ORDER BY created_at;

-- name: ListHouseholdsByUser :many
-- The user's households with their role in each — backs the switcher.
SELECT h.*, m.role AS member_role
FROM household.households h
JOIN household.household_member m
  ON m.household_id = h.household_id
WHERE m.user_id = $1
ORDER BY m.created_at;

-- name: CountMembers :one
SELECT count(*)
FROM household.household_member
WHERE household_id = $1;

-- name: UpsertMembership :one
-- Joins a user to a household; on re-join the role is refreshed. The
-- caller's users-row active pointer syncs separately (identity service),
-- inside the same ambient transaction.
INSERT INTO household.household_member (household_id, user_id, role, created_by)
VALUES ($1, $2, $3, $4)
ON CONFLICT (household_id, user_id) DO UPDATE
SET role       = EXCLUDED.role,
    updated_by = EXCLUDED.created_by,
    updated_at = now()
RETURNING *;

-- name: DeleteMembership :execrows
DELETE FROM household.household_member
WHERE household_id = $1
  AND user_id = $2;

-- name: DeleteHousehold :execrows
-- Dissolve-on-merge (LEN-26): removes a sole-owned household after its
-- stock/plans/lists/events were reassigned. users.household_id is a
-- RESTRICT FK — the caller's pointer must move off first. Remaining
-- references (memberships, invites, deltas, routes, links) CASCADE;
-- notification/push history SET NULLs.
DELETE FROM household.households
WHERE household_id = $1;
