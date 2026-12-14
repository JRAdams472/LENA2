"use client";

import * as React from "react";
import { styled, useTheme } from "@mui/material/styles";
import Box from "@mui/material/Box";
import AppBar from "@mui/material/AppBar";
import Toolbar from "@mui/material/Toolbar";
import Typography from "@mui/material/Typography";
import IconButton from "@mui/material/IconButton";
import Drawer from "@mui/material/Drawer";
import List from "@mui/material/List";
import ListItem from "@mui/material/ListItem";
import ListItemButton from "@mui/material/ListItemButton";
import ListItemText from "@mui/material/ListItemText";
import Collapse from "@mui/material/Collapse";
import Divider from "@mui/material/Divider";
import MenuIcon from "@mui/icons-material/Menu";
import ExpandLess from "@mui/icons-material/ExpandLess";
import ExpandMore from "@mui/icons-material/ExpandMore";
import DashboardIcon from "@mui/icons-material/Dashboard";
import InventoryIcon from "@mui/icons-material/Inventory";
import WineBarIcon from "@mui/icons-material/WineBar";
import MenuBookIcon from "@mui/icons-material/MenuBook";
import RestaurantIcon from "@mui/icons-material/Restaurant";
import ListItemIcon from "@mui/material/ListItemIcon";
import Badge from "@mui/material/Badge";
import Menu from "@mui/material/Menu";
import MenuItem from "@mui/material/MenuItem";
import NotificationsIcon from "@mui/icons-material/Notifications";
import AutoAwesomeIcon from "@mui/icons-material/AutoAwesome";
import SettingsIcon from "@mui/icons-material/Settings";
import AccountCircleIcon from "@mui/icons-material/AccountCircle";
import LogoutIcon from "@mui/icons-material/Logout";
import Link from "next/link";
import { usePathname, useRouter } from "next/navigation";
import Button from "@mui/material/Button";
import { api, isApiErrorKind } from "@/lib/api";
import {
  notificationHref,
  notificationText,
  timeAgo,
  unreadNotificationIds,
} from "@/lib/notifications";
import { lineClamp, paletteFor } from "@/lib/themeVars";
import { HouseholdNotification } from "@/lib/types";
import { useAuth } from "@/app/auth/AuthProvider";
import { useMe } from "@/app/auth/useMe";
import ApprovalGate from "@/app/components/ApprovalGate";
import AppSwitchPrompt from "@/app/components/AppSwitchPrompt";
import LoginScreen from "@/app/components/LoginScreen";
import LenaLogo from "@/app/components/LenaLogo";
import ThemeModeButton from "@/app/components/ThemeModeButton";

const DRAWER_WIDTH = 260;
const APPBAR_HEIGHT = 96;

// The nav Box below reserves DRAWER_WIDTH in the flex row (the permanent
// drawer's paper is position:fixed), so Main must not offset again —
// marginLeft here would double the gap.
const Main = styled("main")(({ theme }) => ({
  flexGrow: 1,
  minWidth: 0,
  padding: theme.spacing(3),
  paddingTop: APPBAR_HEIGHT + 16,
  // Print is paper, not the app shell — no chrome offsets.
  "@media print": { padding: 0 },
}));

interface NavItem {
  label: string;
  href: string;
  adminOnly?: boolean;
  children?: NavItem[];
}

type NavEntry = { label: string; href?: string; adminOnly?: boolean; children?: NavItem[] };

const CORE_NAV: NavEntry[] = [
  { label: "Dashboard", href: "/member" },
  {
    label: "Meal Planning",
    children: [
      { label: "Weekly Plan", href: "/member/meal-plans" },
      { label: "Events", href: "/member/events" },
      { label: "Grocery Lists", href: "/member/grocery-lists" },
    ],
  },
  {
    label: "Recipes",
    children: [
      { label: "Recipes", href: "/member/recipes" },
      { label: "Categories", href: "/member/recipes/categories", adminOnly: true },
      { label: "Pending Reviews", href: "/member/recipes/pending", adminOnly: true },
    ],
  },
  {
    label: "Inventory",
    children: [
      { label: "Items", href: "/member/inventory/items" },
      { label: "Ingredients", href: "/member/inventory/ingredients", adminOnly: true },
      { label: "Allergens", href: "/member/inventory/allergens", adminOnly: true },
      { label: "Allergen Suggestions", href: "/member/inventory/allergen-suggestions", adminOnly: true },
      { label: "Link Review", href: "/member/inventory/item-link-review", adminOnly: true },
      { label: "Brands", href: "/member/inventory/brands", adminOnly: true },
      { label: "Categories", href: "/member/inventory/categories", adminOnly: true },
      { label: "Food Flavors", href: "/member/inventory/food-flavors", adminOnly: true },
      { label: "Food Nutrients", href: "/member/inventory/food-nutrients", adminOnly: true },
      { label: "Nutrient Types", href: "/member/inventory/nutrient-types", adminOnly: true },
      { label: "Flavor Profiles", href: "/member/inventory/flavor-profiles", adminOnly: true },
    ],
  },
  {
    label: "Wine",
    children: [
      { label: "Bottles", href: "/member/wine/bottles" },
      { label: "Countries", href: "/member/wine/countries", adminOnly: true },
      { label: "Regions", href: "/member/wine/regions", adminOnly: true },
      { label: "Types", href: "/member/wine/types", adminOnly: true },
      { label: "Vintages", href: "/member/wine/vintages", adminOnly: true },
      { label: "Grape Varieties", href: "/member/wine/grape-varieties", adminOnly: true },
      { label: "Wine Flavor Profiles", href: "/member/wine/wine-flavor-profiles", adminOnly: true },
    ],
  },
];

// Bottom zone: collapsible captioned groups pinned to the drawer foot.
const BOTTOM_NAV: NavEntry[] = [
  {
    label: "Administration",
    adminOnly: true,
    children: [
      { label: "Users", href: "/member/users", adminOnly: true },
      { label: "Pending Items", href: "/member/items/pending", adminOnly: true },
    ],
  },
  {
    label: "Account",
    children: [
      { label: "Household", href: "/member/household" },
      { label: "Profile", href: "/member/profile" },
    ],
  },
];

function isActive(pathname: string, href: string): boolean {
  // Prefix match keeps the section highlighted on detail routes
  // (/member/recipes/12 highlights Recipes).
  return pathname === href || pathname.startsWith(`${href}/`);
}

function isGroupActive(pathname: string, children: NavItem[]): boolean {
  return children.some((child) => isActive(pathname, child.href));
}

// NotificationBell polls the unread count every 30s while idle. Opening
// the menu fetches the feed and refreshes it every 5s until closed — the
// recipes/pending cadence precedent. Reading is per-item: clicking a
// notification marks just that one read; "Mark all read" stays a manual
// action so opening the bell never silently clears the badge.
// Deliberately not react-query: AdminLayout must render without
// QueryClientProvider (same constraint as useMe).
function NotificationBell() {
  const router = useRouter();
  const [anchor, setAnchor] = React.useState<HTMLElement | null>(null);
  const [unread, setUnread] = React.useState(0);
  const [items, setItems] = React.useState<HouseholdNotification[]>([]);
  // Session-local read marks — the server exposes only an unread count,
  // so rows we marked here keep their dot off until readAt lands.
  const [readIds, setReadIds] = React.useState<ReadonlySet<number>>(
    () => new Set()
  );

  React.useEffect(() => {
    let cancelled = false;
    const load = () =>
      api
        .getUnreadNotificationCount()
        .then((n) => !cancelled && setUnread(n))
        .catch(() => {});
    load();
    const timer = setInterval(load, 30000);
    return () => {
      cancelled = true;
      clearInterval(timer);
    };
  }, []);

  React.useEffect(() => {
    if (anchor === null) return;
    let cancelled = false;
    const load = () =>
      api
        .getMyNotifications(20)
        .then((ns) => !cancelled && setItems(ns))
        .catch(() => {});
    load();
    const timer = setInterval(load, 5000);
    return () => {
      cancelled = true;
      clearInterval(timer);
    };
  }, [anchor]);

  const unreadSet = unreadNotificationIds(items, unread, readIds);
  const isUnread = (n: HouseholdNotification) =>
    unreadSet.has(n.notificationID);

  const markOne = (n: HouseholdNotification) => {
    setReadIds((prev) =>
      prev.has(n.notificationID) ? prev : new Set(prev).add(n.notificationID)
    );
    api.markNotificationRead(n.notificationID).catch(() => {});
  };

  const open = (n: HouseholdNotification) => {
    if (isUnread(n)) {
      markOne(n);
      setUnread((u) => Math.max(0, u - 1));
    }
    setAnchor(null);
    router.push(notificationHref(n));
  };

  const markAll = () => {
    api.markAllNotificationsRead().catch(() => {});
    setReadIds((prev) => {
      const next = new Set(prev);
      items.forEach((n) => next.add(n.notificationID));
      return next;
    });
    setUnread(0);
  };

  const hasUnread = unreadSet.size > 0;

  return (
    <>
      <IconButton
        color="inherit"
        aria-label="notifications"
        onClick={(e) => setAnchor(e.currentTarget)}
        sx={{ mr: 1 }}
      >
        <Badge badgeContent={unread} color="error" data-testid="notification-badge">
          <NotificationsIcon />
        </Badge>
      </IconButton>
      <Menu
        anchorEl={anchor}
        open={anchor !== null}
        onClose={() => setAnchor(null)}
      >
        {items.length === 0 && <MenuItem disabled>No notifications</MenuItem>}
        {items.map((n) => (
          <MenuItem key={n.notificationID} onClick={() => open(n)}>
            <ListItemText
              primary={
                <Box
                  component="span"
                  sx={{ display: "flex", alignItems: "center", gap: 1 }}
                >
                  {isUnread(n) && (
                    <Box
                      component="span"
                      data-testid={`unread-dot-${n.notificationID}`}
                      sx={{
                        width: 8,
                        height: 8,
                        borderRadius: "50%",
                        bgcolor: "primary.main",
                        flexShrink: 0,
                      }}
                    />
                  )}
                  {notificationText(n)}
                </Box>
              }
              secondary={
                <>
                  <Box component="span" sx={lineClamp(2)}>
                    {n.body}
                  </Box>
                  {n.body ? <br /> : null}
                  {timeAgo(n.createdAt)}
                </>
              }
              slotProps={{ primary: { sx: lineClamp(2) } }}
            />
            {n.kind === "ITEM_EXPIRING" && n.itemId != null && (
              <Button
                size="small"
                onClick={(e) => {
                  e.stopPropagation();
                  api
                    .addItemToCurrentGroceryList(n.itemId as number)
                    .then(() => {
                      setAnchor(null);
                      router.push("/member/grocery-lists");
                    })
                    .catch(() => {});
                }}
              >
                Add to list
              </Button>
            )}
          </MenuItem>
        ))}
        <Divider />
        <MenuItem onClick={markAll} disabled={!hasUnread}>
          <ListItemText primary="Mark all read" />
        </MenuItem>
        <MenuItem
          onClick={() => {
            setAnchor(null);
            router.push("/member/notifications");
          }}
        >
          <ListItemIcon>
            <SettingsIcon fontSize="small" />
          </ListItemIcon>
          <ListItemText primary="Notification settings" />
        </MenuItem>
      </Menu>
    </>
  );
}

function navGroupIcon(label: string) {
  switch (label) {
    case "Inventory":
      return <InventoryIcon />;
    case "Wine":
      return <WineBarIcon />;
    case "Recipes":
      return <MenuBookIcon />;
    case "Meal Planning":
      return <RestaurantIcon />;
    default:
      return null;
  }
}

export default function AdminLayout({
  children,
}: {
  children: React.ReactNode;
}) {
  const theme = useTheme();
  const pathname = usePathname() ?? "";
  const { user, signOut } = useAuth();
  const { isAdmin, error: meError } = useMe();
  const [mobileOpen, setMobileOpen] = React.useState(false);

  const [openGroups, setOpenGroups] = React.useState<Record<string, boolean>>(
    () => {
      const initial: Record<string, boolean> = {};
      CORE_NAV.forEach((group) => {
        if (group.children) {
          initial[group.label] = isGroupActive(pathname, group.children);
        }
      });
      // Bottom-zone captions start expanded so their links stay visible.
      BOTTOM_NAV.forEach((group) => {
        if (group.children) {
          initial[group.label] = true;
        }
      });
      return initial;
    }
  );

  const toggleGroup = (label: string) => {
    setOpenGroups((prev) => ({ ...prev, [label]: !prev[label] }));
  };

  if (!user) {
    return <LoginScreen />;
  }

  // The ID token is valid but the account sits behind the admin-approval
  // barrier (LEN-127) — render the gate instead of any member chrome so
  // no household data mounts for a pending/denied user.
  if (isApiErrorKind(meError, "account_pending")) {
    return <ApprovalGate />;
  }
  if (isApiErrorKind(meError, "account_denied")) {
    return <ApprovalGate denied />;
  }

  const renderNavGroup = (group: NavEntry, caption: boolean) => {
    const active = isGroupActive(pathname, group.children!);
    const icon = navGroupIcon(group.label);
    const expand = openGroups[group.label] ? (
      <ExpandLess fontSize={caption ? "small" : "medium"} />
    ) : (
      <ExpandMore fontSize={caption ? "small" : "medium"} />
    );

    return (
      <React.Fragment key={group.label}>
        <ListItem disablePadding>
          <ListItemButton
            onClick={() => toggleGroup(group.label)}
            selected={active}
          >
            {icon && <ListItemIcon>{icon}</ListItemIcon>}
            <ListItemText
              primary={group.label}
              slotProps={
                caption
                  ? {
                      primary: {
                        variant: "overline",
                        color: "text.secondary",
                        sx: { lineHeight: 1.5 },
                      },
                    }
                  : undefined
              }
            />
            {expand}
          </ListItemButton>
        </ListItem>
        <Collapse
          in={openGroups[group.label]}
          timeout="auto"
          unmountOnExit
        >
          <List component="div" disablePadding>
            {group.children!.filter((child) => !child.adminOnly || isAdmin).map((child) => (
              <ListItem key={child.href} disablePadding>
                <ListItemButton
                  component={Link}
                  href={child.href}
                  selected={isActive(pathname, child.href)}
                  onClick={() => setMobileOpen(false)}
                  sx={{ pl: caption ? 3 : 4 }}
                >
                  <ListItemText primary={child.label} />
                </ListItemButton>
              </ListItem>
            ))}
          </List>
        </Collapse>
      </React.Fragment>
    );
  };

  const renderNavLeaf = (group: NavEntry) => (
    <ListItem key={group.href!} disablePadding>
      <ListItemButton
        component={Link}
        href={group.href!}
        selected={isActive(pathname, group.href!)}
        onClick={() => setMobileOpen(false)}
      >
        {group.label === "Dashboard" && (
          <ListItemIcon>
            <DashboardIcon />
          </ListItemIcon>
        )}
        <ListItemText primary={group.label} />
      </ListItemButton>
    </ListItem>
  );

  const renderNavEntry = (group: NavEntry, caption = false) =>
    group.children ? renderNavGroup(group, caption) : renderNavLeaf(group);

  const drawerContent = (
    <Box
      sx={{
        display: "flex",
        flexDirection: "column",
        flex: 1,
        minHeight: 0,
      }}
    >
      <Box
        sx={{
          height: 64,
          flexShrink: 0,
          display: { xs: "flex", md: "none" },
          alignItems: "center",
          justifyContent: "center",
          borderBottom: `1px solid ${paletteFor(theme).divider}`,
        }}
      >
        <LenaLogo size={24} />
      </Box>
      <Box sx={{ flexGrow: 1, overflow: "auto" }}>
        <List component="nav" aria-label="main navigation">
          {CORE_NAV.filter((item) => !item.adminOnly || isAdmin).map((group) =>
            renderNavEntry(group)
          )}
        </List>
      </Box>
      <Divider sx={{ flexShrink: 0 }} />
      <List
        component="nav"
        aria-label="secondary navigation"
        sx={{ flexShrink: 0, py: 1 }}
      >
        {BOTTOM_NAV.filter((item) => !item.adminOnly || isAdmin).map((group) =>
          renderNavEntry(group, true)
        )}
      </List>
    </Box>
  );

  return (
    <Box sx={{ display: "flex" }}>
      <AppBar
        position="fixed"
        sx={{
          width: "100%",
          zIndex: theme.zIndex.drawer + 1,
          "@media print": { display: "none" },
        }}
      >
        <Toolbar sx={{ minHeight: APPBAR_HEIGHT, alignItems: "stretch" }}>
          <IconButton
            color="inherit"
            edge="start"
            aria-label="Open navigation"
            onClick={() => setMobileOpen(!mobileOpen)}
            sx={{ mr: 2, display: { md: "none" }, alignSelf: "center" }}
          >
            <MenuIcon />
          </IconButton>
          <Box sx={{ display: "flex", alignItems: "center", flexGrow: 1 }}>
            <LenaLogo size={26} iconColor="inherit" textColor="inherit" />
          </Box>
          <Box
            sx={{
              display: "flex",
              flexDirection: "column",
              justifyContent: "center",
            }}
          >
            <Box
              sx={{
                display: "flex",
                alignItems: "center",
                justifyContent: "flex-end",
                height: APPBAR_HEIGHT / 2,
              }}
            >
              {user && (
                <>
                  <NotificationBell />
                  <ThemeModeButton />
                  <Box
                    sx={{
                      display: "flex",
                      alignItems: "center",
                      gap: 0.75,
                      borderRadius: 999,
                      px: 1.5,
                      py: 0.5,
                      mr: 1,
                      bgcolor: `color-mix(in srgb, ${paletteFor(theme).primary.contrastText} 15%, transparent)`,
                    }}
                  >
                    <AccountCircleIcon fontSize="small" />
                    <Typography
                      variant="body2"
                      sx={{ display: { xs: "none", sm: "block" } }}
                    >
                      {user.email}
                    </Typography>
                  </Box>
                  <IconButton
                    color="inherit"
                    aria-label="Sign out"
                    onClick={signOut}
                  >
                    <LogoutIcon />
                  </IconButton>
                </>
              )}
            </Box>
            <Box
              sx={{
                display: "flex",
                alignItems: "center",
                justifyContent: "flex-end",
                height: APPBAR_HEIGHT / 2,
              }}
            >
              <Button
                component={Link}
                href="/member/assistant"
                color="inherit"
                startIcon={<AutoAwesomeIcon />}
                aria-label="Ask Dot"
                aria-current={pathname === "/member/assistant" ? "page" : undefined}
                sx={{
                  textTransform: "none",
                  fontWeight: 600,
                  borderRadius: 999,
                  mr: 0.5,
                  minWidth: { xs: 0, sm: 64 },
                  px: { xs: 1, sm: 2 },
                  "& .MuiButton-startIcon": {
                    mr: { xs: 0, sm: 1 },
                    ml: { xs: 0, sm: -0.5 },
                  },
                  ...(pathname === "/member/assistant" && {
                    bgcolor: `color-mix(in srgb, ${paletteFor(theme).primary.contrastText} 15%, transparent)`,
                  }),
                }}
              >
                <Box
                  component="span"
                  sx={{ display: { xs: "none", sm: "inline" } }}
                >
                  Ask Dot
                </Box>
              </Button>
            </Box>
          </Box>
        </Toolbar>
      </AppBar>

      <Box
        component="nav"
        sx={{
          width: { md: DRAWER_WIDTH },
          flexShrink: { md: 0 },
          "@media print": { display: "none" },
        }}
      >
        <Drawer
          variant="temporary"
          open={mobileOpen}
          onClose={() => setMobileOpen(false)}
          ModalProps={{ keepMounted: true }}
          sx={{
            display: { xs: "block", md: "none" },
            "& .MuiDrawer-paper": {
              boxSizing: "border-box",
              width: DRAWER_WIDTH,
            },
          }}
        >
          {drawerContent}
        </Drawer>
        <Drawer
          variant="permanent"
          open
          sx={{
            display: { xs: "none", md: "block" },
            "& .MuiDrawer-paper": {
              boxSizing: "border-box",
              width: DRAWER_WIDTH,
            },
          }}
        >
          <Box
            sx={{
              height: APPBAR_HEIGHT,
              flexShrink: 0,
              borderBottom: `1px solid ${paletteFor(theme).divider}`,
            }}
          />
          {drawerContent}
        </Drawer>
      </Box>

      <Main>{children}</Main>
      <AppSwitchPrompt />
    </Box>
  );
}
