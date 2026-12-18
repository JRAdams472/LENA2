"use client";

import { useEffect, useState } from "react";
import Snackbar from "@mui/material/Snackbar";
import Alert from "@mui/material/Alert";
import { subscribeErrorReports } from "@/lib/reportError";

// ErrorSnackbarHost renders the visible half of the LEN-242 error bus —
// one snackbar at a time, newest report wins. Mounted once in Providers
// so every page (member and public) is covered.
export default function ErrorSnackbarHost() {
  const [message, setMessage] = useState<string | null>(null);

  useEffect(() => subscribeErrorReports((m) => setMessage(m)), []);

  return (
    <Snackbar
      open={message != null}
      autoHideDuration={8000}
      onClose={() => setMessage(null)}
      anchorOrigin={{ vertical: "bottom", horizontal: "center" }}
    >
      <Alert
        severity="error"
        variant="filled"
        onClose={() => setMessage(null)}
        sx={{ width: "100%" }}
      >
        {message}
      </Alert>
    </Snackbar>
  );
}
