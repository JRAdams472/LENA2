import "@testing-library/jest-dom";
import { render, screen } from "@testing-library/react";
import AuthNotice from "@/app/components/AuthNotice";

describe("AuthNotice (LEN-242)", () => {
  beforeEach(() => window.sessionStorage.clear());

  it("shows the session-expired notice once when the flag is set", async () => {
    window.sessionStorage.setItem("lena_auth_notice", "session_expired");
    render(<AuthNotice />);
    expect(
      await screen.findByText(/session has expired/, undefined, {
        timeout: 2000,
      }),
    ).toBeInTheDocument();
    // The flag is consumed — a remount must not repeat the notice.
    expect(window.sessionStorage.getItem("lena_auth_notice")).toBeNull();
  });

  it("renders nothing without the flag", () => {
    render(<AuthNotice />);
    expect(screen.queryByText(/session has expired/)).not.toBeInTheDocument();
  });
});
