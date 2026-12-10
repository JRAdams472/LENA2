"use client";

import IconButton from "@mui/material/IconButton";
import Tooltip from "@mui/material/Tooltip";
import StarIcon from "@mui/icons-material/Star";
import StarBorderIcon from "@mui/icons-material/StarBorder";

interface FavoriteToggleProps {
  favorite: boolean;
  // True while the toggle mutation is in flight — blocks a second click
  // so rapid taps can't fire competing writes.
  pending?: boolean;
  onToggle: (favorite: boolean) => void;
}

// The one favorite model: an instant star toggle rendered in table rows.
// No dialogs, no switches buried in edit forms — one click flips it.
export default function FavoriteToggle({
  favorite,
  pending = false,
  onToggle,
}: FavoriteToggleProps) {
  return (
    <Tooltip title={favorite ? "Remove from favorites" : "Add to favorites"}>
      <span>
        <IconButton
          size="small"
          aria-label={favorite ? "Remove from favorites" : "Add to favorites"}
          aria-pressed={favorite}
          disabled={pending}
          onClick={(e) => {
            // Row clicks open detail/edit in most tables — the star must
            // not trigger them.
            e.stopPropagation();
            onToggle(!favorite);
          }}
          sx={{
            color: favorite ? "#D9B26A" : "action.disabled",
            "&:hover": { color: favorite ? "#C09A4E" : "action.active" },
          }}
        >
          {favorite ? (
            <StarIcon fontSize="small" />
          ) : (
            <StarBorderIcon fontSize="small" />
          )}
        </IconButton>
      </span>
    </Tooltip>
  );
}
