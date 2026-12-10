"use client";

import { useState } from "react";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import Alert from "@mui/material/Alert";
import Box from "@mui/material/Box";
import Button from "@mui/material/Button";
import StatusChip from "@/app/components/StatusChip";
import CircularProgress from "@mui/material/CircularProgress";
import Dialog from "@mui/material/Dialog";
import DialogActions from "@mui/material/DialogActions";
import DialogContent from "@mui/material/DialogContent";
import DialogContentText from "@mui/material/DialogContentText";
import DialogTitle from "@mui/material/DialogTitle";
import IconButton from "@mui/material/IconButton";
import List from "@mui/material/List";
import ListItem from "@mui/material/ListItem";
import ListItemText from "@mui/material/ListItemText";
import Menu from "@mui/material/Menu";
import MenuItem from "@mui/material/MenuItem";
import Paper from "@mui/material/Paper";
import TextField from "@mui/material/TextField";
import Typography from "@mui/material/Typography";
import MoreVertIcon from "@mui/icons-material/MoreVert";
import { api, ApiError } from "@/lib/api";
import ConfirmDialog from "@/app/components/ConfirmDialog";
import {
  Household,
  HouseholdMember,
  HouseholdRole,
  HouseholdUser,
} from "@/lib/types";
import { useMe } from "@/app/auth/useMe";

const MAX_MEMBERS = 10;

function userName(u: HouseholdUser): string {
  return (
    u.displayName ??
    [u.firstName, u.lastName].filter(Boolean).join(" ") ??
    `User ${u.userID}`
  );
}

function householdName(h: Household): string {
  return h.name ?? "Unnamed household";
}

function roleChipTone(role: HouseholdRole): "primary" | "success" | "neutral" {
  if (role === "OWNER") return "primary";
  if (role === "ADMIN") return "success";
  return "neutral";
}

export default function HouseholdPage() {
  const queryClient = useQueryClient();
  const { me } = useMe();
  const [term, setTerm] = useState("");
  const [searchTerm, setSearchTerm] = useState("");
  const [error, setError] = useState<string | null>(null);
  const [nameDraft, setNameDraft] = useState<string | null>(null);
  const [menuFor, setMenuFor] = useState<HouseholdMember | null>(null);
  const [menuAnchor, setMenuAnchor] = useState<HTMLElement | null>(null);
  const [createOpen, setCreateOpen] = useState(false);
  const [createName, setCreateName] = useState("");
  const [acceptFor, setAcceptFor] = useState<number | null>(null);
  const [dissolveOpen, setDissolveOpen] = useState(false);
  const [confirmAction, setConfirmAction] = useState<{
    title: string;
    message: string;
    confirmLabel: string;
    run: () => void;
  } | null>(null);

  const householdQuery = useQuery({
    queryKey: ["myHousehold"],
    queryFn: () => api.getMyHousehold(),
  });
  const householdsQuery = useQuery({
    queryKey: ["myHouseholds"],
    queryFn: () => api.getMyHouseholds(),
  });
  const invitesQuery = useQuery({
    queryKey: ["householdInvites"],
    queryFn: () => api.getHouseholdInvites(),
  });
  const searchQuery = useQuery({
    queryKey: ["searchHouseholdUsers", searchTerm],
    queryFn: () => api.searchHouseholdUsers(searchTerm),
    enabled: searchTerm.trim().length >= 2,
  });

  const invalidate = () => {
    queryClient.invalidateQueries({ queryKey: ["myHousehold"] });
    queryClient.invalidateQueries({ queryKey: ["myHouseholds"] });
    queryClient.invalidateQueries({ queryKey: ["householdInvites"] });
    queryClient.invalidateQueries({ queryKey: ["searchHouseholdUsers"] });
    queryClient.invalidateQueries({ queryKey: ["unreadNotificationCount"] });
    queryClient.invalidateQueries({ queryKey: ["myNotifications"] });
    queryClient.invalidateQueries({ queryKey: ["me"] });
  };
  // Pointer-moving mutations (switch/create/accept/leave-active) change
  // which household every scoped page sees — drop the whole cache.
  const invalidateAll = () => queryClient.invalidateQueries();
  const onErr = (e: unknown) =>
    setError(e instanceof ApiError ? e.message : "Request failed");

  const inviteMutation = useMutation({
    mutationFn: (userID: number) => api.inviteHouseholdMember(userID),
    onSuccess: () => {
      setError(null);
      invalidate();
    },
    onError: onErr,
  });
  const acceptMutation = useMutation({
    mutationFn: ({
      inviteID,
      mergeFromHouseholdID,
    }: {
      inviteID: number;
      mergeFromHouseholdID?: number;
    }) => api.acceptHouseholdInvite(inviteID, mergeFromHouseholdID),
    onSuccess: () => {
      setError(null);
      setAcceptFor(null);
      invalidateAll();
    },
    onError: (e) => {
      setAcceptFor(null);
      onErr(e);
    },
  });
  const switchMutation = useMutation({
    mutationFn: (householdID: number) => api.setActiveHousehold(householdID),
    onSuccess: () => {
      setError(null);
      invalidateAll();
    },
    onError: onErr,
  });
  const createMutation = useMutation({
    mutationFn: (name: string) => api.createHousehold(name),
    onSuccess: () => {
      setError(null);
      setCreateOpen(false);
      setCreateName("");
      invalidateAll();
    },
    onError: onErr,
  });
  const declineMutation = useMutation({
    mutationFn: (inviteID: number) => api.declineHouseholdInvite(inviteID),
    onSuccess: () => {
      setError(null);
      invalidate();
    },
    onError: onErr,
  });
  const cancelMutation = useMutation({
    mutationFn: (inviteID: number) => api.cancelHouseholdInvite(inviteID),
    onSuccess: () => {
      setError(null);
      invalidate();
    },
    onError: onErr,
  });
  const leaveMutation = useMutation({
    mutationFn: (householdID?: number) => api.leaveHousehold(householdID),
    onSuccess: () => {
      setError(null);
      setDissolveOpen(false);
      invalidateAll();
    },
    onError: onErr,
  });
  const renameMutation = useMutation({
    mutationFn: (name: string) => api.renameHousehold(name),
    onSuccess: () => {
      setError(null);
      setNameDraft(null);
      invalidate();
    },
    onError: onErr,
  });
  const setRoleMutation = useMutation({
    mutationFn: ({ userID, role }: { userID: number; role: HouseholdRole }) =>
      api.setHouseholdRole(userID, role),
    onSuccess: () => {
      setError(null);
      closeMenu();
      invalidate();
    },
    // On error the menu stays open — closing it strands the user far
    // from the action that failed, and retrying is a legitimate response.
    onError: onErr,
  });
  const removeMutation = useMutation({
    mutationFn: (userID: number) => api.removeHouseholdMember(userID),
    onSuccess: () => {
      setError(null);
      closeMenu();
      invalidate();
    },
    onError: onErr,
  });
  const transferMutation = useMutation({
    mutationFn: (userID: number) => api.transferHouseholdOwnership(userID),
    onSuccess: () => {
      setError(null);
      closeMenu();
      invalidate();
    },
    onError: onErr,
  });

  function closeMenu() {
    setMenuFor(null);
    setMenuAnchor(null);
  }

  if (
    householdQuery.isLoading ||
    householdsQuery.isLoading ||
    invitesQuery.isLoading ||
    !me
  ) {
    return (
      <Box sx={{ display: "flex", justifyContent: "center", mt: 8 }}>
        <CircularProgress />
      </Box>
    );
  }
  if (householdQuery.error)
    return (
      <Alert severity="error">{(householdQuery.error as Error).message}</Alert>
    );
  if (householdsQuery.error)
    return (
      <Alert severity="error">{(householdsQuery.error as Error).message}</Alert>
    );
  if (invitesQuery.error)
    return (
      <Alert severity="error">{(invitesQuery.error as Error).message}</Alert>
    );

  const household = householdQuery.data;
  const households = householdsQuery.data ?? [];
  // A household I solely own is merge-eligible on invite accept — its data
  // folds into the destination and the empty source is deleted. The list is
  // membership-ordered, so the earliest sole-owned home is offered.
  const mergeSource = households.find(
    (h) => h.members.length === 1 && h.myRole === "OWNER"
  );
  const invites = invitesQuery.data ?? [];
  const incoming = invites.filter((i) => i.toUser.userID === me.userID);
  const outgoing = invites.filter((i) => i.fromUser.userID === me.userID);
  const memberCount = household?.members.length ?? 0;
  const isOwner = household?.myRole === "OWNER";
  const isAdmin = household?.myRole === "ADMIN";
  const atCap = memberCount >= MAX_MEMBERS;

  // Mirrors the backend matrix: owner acts on admins/members, admin acts on
  // members only, nobody acts on the owner or themselves.
  const canManage = (m: HouseholdMember): boolean => {
    if (m.isMe || m.role === "OWNER") return false;
    if (isOwner) return true;
    return isAdmin && m.role === "MEMBER";
  };

  return (
    <Box sx={{ maxWidth: 640, display: "flex", flexDirection: "column", gap: 3, mx: "auto" }}>
      <Typography variant="h4">Household</Typography>
      {error && <Alert severity="error">{error}</Alert>}

      <Paper sx={{ p: 2 }}>
        <Box
          sx={{
            display: "flex",
            alignItems: "center",
            justifyContent: "space-between",
            mb: 1,
          }}
        >
          <Typography variant="h6">Your households</Typography>
          <Button size="small" onClick={() => setCreateOpen(true)}>
            New household
          </Button>
        </Box>
        <List dense>
          {households.map((h) => (
            <ListItem
              key={h.householdID}
              secondaryAction={
                h.isActive ? (
                  <StatusChip label="active" tone="primary" />
                ) : (
                  <Box sx={{ display: "flex", gap: 1 }}>
                    <Button
                      size="small"
                      variant="outlined"
                      aria-label={`Switch to ${householdName(h)}`}
                      onClick={() => switchMutation.mutate(h.householdID)}
                      disabled={switchMutation.isPending}
                    >
                      Switch
                    </Button>
                    <Button
                      size="small"
                      color="error"
                      aria-label={`Leave ${householdName(h)}`}
                      onClick={() =>
                        setConfirmAction({
                          title: "Leave Household",
                          message: `Leave ${householdName(h)}? Your shared data stays with the household.`,
                          confirmLabel: "Leave",
                          run: () => leaveMutation.mutate(h.householdID),
                        })
                      }
                      disabled={leaveMutation.isPending}
                    >
                      Leave
                    </Button>
                  </Box>
                )
              }
            >
              <ListItemText
                primary={householdName(h)}
                secondary={`${h.members.length} member${h.members.length === 1 ? "" : "s"} · ${h.myRole.toLowerCase()}`}
              />
            </ListItem>
          ))}
        </List>
      </Paper>

      <Paper sx={{ p: 2 }}>
        {isOwner ? (
          <Box
            component="form"
            onSubmit={(e) => {
              e.preventDefault();
              renameMutation.mutate(nameDraft ?? "");
            }}
            sx={{ display: "flex", gap: 1, mb: 1 }}
          >
            <TextField
              label="Household name"
              value={nameDraft ?? household?.name ?? ""}
              onChange={(e) => setNameDraft(e.target.value)}
              size="small"
              fullWidth
              slotProps={{ htmlInput: { maxLength: 100 } }}
            />
            <Button
              type="submit"
              variant="outlined"
              disabled={
                renameMutation.isPending ||
                nameDraft == null ||
                nameDraft.trim() === "" ||
                nameDraft === (household?.name ?? "")
              }
            >
              Save
            </Button>
          </Box>
        ) : (
          household?.name && (
            <Typography variant="h6" gutterBottom>
              {household.name}
            </Typography>
          )
        )}
        <Typography variant="h6" gutterBottom>
          Members
        </Typography>
        <Typography variant="body2" color="text.secondary" gutterBottom>
          {memberCount} of {MAX_MEMBERS} members
        </Typography>
        <List dense>
          {(household?.members ?? []).map((m) => (
            <ListItem
              key={m.user.userID}
              secondaryAction={
                canManage(m) ? (
                  <IconButton
                    aria-label={`Manage ${userName(m.user)}`}
                    onClick={(e) => {
                      setMenuFor(m);
                      setMenuAnchor(e.currentTarget);
                    }}
                  >
                    <MoreVertIcon />
                  </IconButton>
                ) : undefined
              }
            >
              <ListItemText
                primary={
                  <Box sx={{ display: "flex", alignItems: "center", gap: 1 }}>
                    {userName(m.user)}
                    <StatusChip
                      label={m.role.toLowerCase()}
                      tone={roleChipTone(m.role)}
                    />
                    {m.isMe && (
                      <Typography variant="body2" color="text.secondary">
                        you
                      </Typography>
                    )}
                  </Box>
                }
              />
            </ListItem>
          ))}
        </List>
        <Menu
          anchorEl={menuAnchor}
          open={menuAnchor !== null}
          onClose={closeMenu}
        >
          {menuFor && isOwner && (
            <MenuItem
              onClick={() =>
                setRoleMutation.mutate({
                  userID: menuFor.user.userID,
                  role: menuFor.role === "ADMIN" ? "MEMBER" : "ADMIN",
                })
              }
            >
              {menuFor.role === "ADMIN" ? "Demote to member" : "Make admin"}
            </MenuItem>
          )}
          {menuFor && isOwner && (
            <MenuItem
              onClick={() => {
                const target = menuFor;
                closeMenu();
                setConfirmAction({
                  title: "Transfer Ownership",
                  message: `Transfer ownership to ${userName(target.user)}? You will become a regular member.`,
                  confirmLabel: "Transfer",
                  run: () => transferMutation.mutate(target.user.userID),
                });
              }}
            >
              Transfer ownership
            </MenuItem>
          )}
          {menuFor && canManage(menuFor) && (
            <MenuItem
              onClick={() => {
                const target = menuFor;
                closeMenu();
                setConfirmAction({
                  title: "Remove Member",
                  message: `Remove ${userName(target.user)} from the household? They get a fresh empty pantry; their shared data stays here.`,
                  confirmLabel: "Remove",
                  run: () => removeMutation.mutate(target.user.userID),
                });
              }}
            >
              Remove from household
            </MenuItem>
          )}
        </Menu>
        {memberCount > 1 && (
          <Button
            color="error"
            onClick={() => {
              setConfirmAction({
                title: "Leave Household",
                message:
                  "Leave this household? You will get a fresh empty pantry, cellar, meal plans, and grocery lists; your data stays with the household.",
                confirmLabel: "Leave",
                run: () => leaveMutation.mutate(household?.householdID),
              })
            }}
            disabled={leaveMutation.isPending}
          >
            Leave household
          </Button>
        )}
        {memberCount === 1 && household && (
          <Button
            color="error"
            onClick={() => setDissolveOpen(true)}
            disabled={leaveMutation.isPending}
          >
            Dissolve household
          </Button>
        )}
      </Paper>

      {incoming.length > 0 && (
        <Paper sx={{ p: 2 }}>
          <Typography variant="h6" gutterBottom>
            Invitations
          </Typography>
          <List dense>
            {incoming.map((inv) => (
              <ListItem
                key={inv.inviteID}
                secondaryAction={
                  <Box sx={{ display: "flex", gap: 1 }}>
                    <Button
                      size="small"
                      variant="contained"
                      onClick={() => {
                        if (mergeSource) {
                          setAcceptFor(inv.inviteID);
                        } else {
                          acceptMutation.mutate({ inviteID: inv.inviteID });
                        }
                      }}
                      disabled={acceptMutation.isPending}
                    >
                      Accept
                    </Button>
                    <Button
                      size="small"
                      onClick={() => declineMutation.mutate(inv.inviteID)}
                      disabled={declineMutation.isPending}
                    >
                      Decline
                    </Button>
                  </Box>
                }
              >
                <ListItemText
                  primary={`${userName(inv.fromUser)} invited you`}
                  secondary="Joining makes theirs your active household."
                />
              </ListItem>
            ))}
          </List>
        </Paper>
      )}

      {outgoing.length > 0 && (
        <Paper sx={{ p: 2 }}>
          <Typography variant="h6" gutterBottom>
            Sent invitations
          </Typography>
          <List dense>
            {outgoing.map((inv) => (
              <ListItem
                key={inv.inviteID}
                secondaryAction={
                  <Button
                    size="small"
                    onClick={() => cancelMutation.mutate(inv.inviteID)}
                    disabled={cancelMutation.isPending}
                  >
                    Cancel
                  </Button>
                }
              >
                <ListItemText primary={userName(inv.toUser)} secondary="Pending" />
              </ListItem>
            ))}
          </List>
        </Paper>
      )}

      <Paper sx={{ p: 2 }}>
        <Typography variant="h6" gutterBottom>
          Invite someone
        </Typography>
        {atCap && (
          <Alert severity="info" sx={{ mb: 2 }}>
            This household is at the {MAX_MEMBERS}-member limit.
          </Alert>
        )}
        <Box
          component="form"
          onSubmit={(e) => {
            e.preventDefault();
            setSearchTerm(term);
          }}
          sx={{ display: "flex", gap: 1, mb: 2 }}
        >
          <TextField
            label="Find a member"
            value={term}
            onChange={(e) => setTerm(e.target.value)}
            size="small"
            fullWidth
            helperText="Search by name — only members who opted into search appear. Email invites aren't supported yet."
          />
          <Button type="submit" variant="outlined">
            Search
          </Button>
        </Box>
        {searchTerm.trim().length > 0 && searchTerm.trim().length < 2 && (
          <Typography color="text.secondary">
            Type at least 2 characters to search.
          </Typography>
        )}
        {searchQuery.isLoading && <CircularProgress size={24} />}
        <List dense>
          {(searchQuery.data ?? []).map((u) => (
            <ListItem
              key={u.userID}
              secondaryAction={
                <Button
                  size="small"
                  variant="contained"
                  onClick={() => inviteMutation.mutate(u.userID)}
                  disabled={inviteMutation.isPending || atCap}
                >
                  Invite
                </Button>
              }
            >
              <ListItemText primary={userName(u)} />
            </ListItem>
          ))}
        </List>
        {searchQuery.data?.length === 0 && (
          <Typography color="text.secondary">
            No members found for &ldquo;{searchTerm}&rdquo; — they may not have
            opted into search. Email invites aren&apos;t supported yet.
          </Typography>
        )}
      </Paper>

      <Dialog
        open={createOpen}
        onClose={() => setCreateOpen(false)}
        maxWidth="xs"
        fullWidth
      >
        <DialogTitle>New household</DialogTitle>
        <Box
          component="form"
          onSubmit={(e) => {
            e.preventDefault();
            createMutation.mutate(createName);
          }}
        >
          <DialogContent>
            <DialogContentText sx={{ mb: 2 }}>
              Creates a separate pantry, cellar, meal plans, and grocery
              lists, and switches you to it.
            </DialogContentText>
            <TextField
              label="Household name"
              value={createName}
              onChange={(e) => setCreateName(e.target.value)}
              size="small"
              fullWidth
              autoFocus
              slotProps={{ htmlInput: { maxLength: 100 } }}
            />
          </DialogContent>
          <DialogActions>
            <Button onClick={() => setCreateOpen(false)}>Cancel</Button>
            <Button
              type="submit"
              variant="contained"
              disabled={createMutation.isPending}
            >
              Create
            </Button>
          </DialogActions>
        </Box>
      </Dialog>

      <Dialog
        open={acceptFor !== null}
        onClose={() => setAcceptFor(null)}
        maxWidth="xs"
        fullWidth
      >
        <DialogTitle>Join this household?</DialogTitle>
        <DialogContent>
          <DialogContentText>
            You can merge {mergeSource ? householdName(mergeSource) : ""} into
            the new household — its pantry, cellar, meal plans, and grocery
            lists move over and the empty household is deleted. Or just join
            and keep it as a separate household.
          </DialogContentText>
        </DialogContent>
        <DialogActions>
          <Button onClick={() => setAcceptFor(null)}>Cancel</Button>
          <Button
            onClick={() =>
              acceptFor !== null &&
              acceptMutation.mutate({ inviteID: acceptFor })
            }
            disabled={acceptMutation.isPending}
          >
            Just join
          </Button>
          <Button
            variant="contained"
            onClick={() =>
              acceptFor !== null &&
              acceptMutation.mutate({
                inviteID: acceptFor,
                mergeFromHouseholdID: mergeSource?.householdID,
              })
            }
            disabled={acceptMutation.isPending}
          >
            Join and merge
          </Button>
        </DialogActions>
      </Dialog>

      <ConfirmDialog
        open={dissolveOpen}
        title="Dissolve this household?"
        message="You're the only member — dissolving permanently deletes the household and everything in it: pantry, cellar, meal plans, and grocery lists. This can't be undone."
        confirmLabel="Dissolve"
        destructive
        busy={leaveMutation.isPending}
        onConfirm={() => leaveMutation.mutate(household?.householdID)}
        onClose={() => setDissolveOpen(false)}
      />
      <ConfirmDialog
        open={confirmAction !== null}
        title={confirmAction?.title ?? ""}
        message={confirmAction?.message ?? ""}
        confirmLabel={confirmAction?.confirmLabel ?? "Confirm"}
        destructive
        onConfirm={() => {
          confirmAction?.run();
          setConfirmAction(null);
        }}
        onClose={() => setConfirmAction(null)}
      />
    </Box>
  );
}
