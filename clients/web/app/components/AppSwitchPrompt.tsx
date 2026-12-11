"use client";

import { useState } from "react";
import Alert from "@mui/material/Alert";
import IconButton from "@mui/material/IconButton";
import Snackbar from "@mui/material/Snackbar";
import CloseIcon from "@mui/icons-material/Close";
import SmartphoneIcon from "@mui/icons-material/Smartphone";
import Link from "@mui/material/Link";
import useMediaQuery from "@mui/material/useMediaQuery";
import { useTheme } from "@mui/material/styles";

const DISMISSED_KEY = "lena_app_prompt_dismissed";

// One-time nudge toward the Flutter app for members browsing on a phone.
// Member chrome only — the marketing site never shows this (there is no
// marketing app), and dismissal is remembered per device in localStorage
// so it can never become a recurring nag.
// The store link appears once the app is published and the build-time URL
// is configured — until then the copy stands alone (LEN-192).
const APP_URL = process.env.NEXT_PUBLIC_MOBILE_APP_URL;

export default function AppSwitchPrompt() {
  const theme = useTheme();
  const isPhone = useMediaQuery(theme.breakpoints.down("md"), { noSsr: true });
  const [dismissed, setDismissed] = useState(
    () =>
      typeof window !== "undefined" &&
      window.localStorage.getItem(DISMISSED_KEY) === "1"
  );

  if (!isPhone || dismissed) return null;

  const dismiss = () => {
    window.localStorage.setItem(DISMISSED_KEY, "1");
    setDismissed(true);
  };

  return (
    <Snackbar
      open
      anchorOrigin={{ vertical: "bottom", horizontal: "center" }}
      // Auto-dismiss after a few seconds — the banner counts as seen either
      // way, so it can never sit over dialog/page actions indefinitely.
      autoHideDuration={8000}
      onClose={dismiss}
      // The snackbar box spans the viewport's bottom edge; keep it click-
      // transparent so it can never cover controls behind it — only the
      // alert itself takes pointer events.
      sx={{
        mb: 1,
        pointerEvents: "none",
        "& .MuiAlert-root": { pointerEvents: "auto" },
        // An app-promotion banner is never part of a printed sheet.
        "@media print": { display: "none" },
      }}
    >
      <Alert
        severity="info"
        icon={<SmartphoneIcon />}
        variant="filled"
        data-testid="app-switch-prompt"
        action={
          <IconButton
            size="small"
            color="inherit"
            aria-label="Dismiss"
            onClick={dismiss}
          >
            <CloseIcon fontSize="small" />
          </IconButton>
        }
      >
        Using LENA on a phone? The mobile app is built for shopping, cook
        mode, and pantry scanning — everything here syncs with it.
        {APP_URL && (
          <>
            {" "}
            <Link
              href={APP_URL}
              target="_blank"
              rel="noopener noreferrer"
              color="inherit"
              underline="always"
            >
              Get the app
            </Link>
          </>
        )}
      </Alert>
    </Snackbar>
  );
}
