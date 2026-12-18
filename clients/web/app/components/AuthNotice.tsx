"use client";

import { useState } from "react";
import Snackbar from "@mui/material/Snackbar";
import Alert from "@mui/material/Alert";

// AuthNotice explains involuntary sign-outs: AuthProvider stashes a flag
// when a 401 ends the session, the landing/login pages render this, and
// the user learns why they're suddenly looking at a signed-out screen
// instead of assuming the app broke. Reads and clears the flag once.
export default function AuthNotice() {
  // The flag is read and consumed in the state initializer — lazy initial
  // state runs once per mount, which is exactly the one-shot semantics the
  // notice wants (no effect, no double-render).
  const [expired, setExpired] = useState(() => {
    if (typeof window === "undefined") return false;
    const hit =
      window.sessionStorage.getItem("lena_auth_notice") === "session_expired";
    if (hit) window.sessionStorage.removeItem("lena_auth_notice");
    return hit;
  });

  return (
    <Snackbar
      open={expired}
      autoHideDuration={10000}
      onClose={() => setExpired(false)}
      anchorOrigin={{ vertical: "top", horizontal: "center" }}
    >
      <Alert
        severity="info"
        variant="filled"
        onClose={() => setExpired(false)}
        sx={{ width: "100%" }}
      >
        Your session has expired — please sign in again.
      </Alert>
    </Snackbar>
  );
}
