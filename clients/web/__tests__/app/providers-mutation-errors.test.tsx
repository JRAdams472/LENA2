import "@testing-library/jest-dom";
import { useMutation } from "@tanstack/react-query";
import { render, waitFor } from "@testing-library/react";
import { QueryClientProvider } from "@tanstack/react-query";
import { useEffect } from "react";

import { makeQueryClient } from "@/app/providers";
import { subscribeErrorReports } from "@/lib/reportError";

// LEN-242: the shared QueryClient's MutationCache surfaces every mutation
// failure through the error bus unless the mutation carries its own
// onError — before this, rejected mutations were silent no-ops.

function Trigger({
  fn,
  onError,
}: {
  fn: () => Promise<unknown>;
  onError?: (e: unknown) => void;
}) {
  const mutation = useMutation({
    mutationFn: fn,
    ...(onError ? { onError } : {}),
  });
  useEffect(() => {
    mutation.mutate();
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, []);
  return null;
}

describe("Providers MutationCache error surfacing (LEN-242)", () => {
  it("reports a mutation failure with no local onError", async () => {
    const reported: string[] = [];
    const unsub = subscribeErrorReports((m) => reported.push(m));
    const client = makeQueryClient();
    render(
      <QueryClientProvider client={client}>
        <Trigger
          fn={() =>
            Promise.reject(new Error("len242 global surfacing test failure"))
          }
        />
      </QueryClientProvider>,
    );
    await waitFor(
      () => expect(reported).toContain("len242 global surfacing test failure"),
      { timeout: 3000 },
    );
    unsub();
  });

  it("does not double-report when the mutation has its own onError", async () => {
    const reported: string[] = [];
    const unsub = subscribeErrorReports((m) => reported.push(m));
    const local = jest.fn();
    const client = makeQueryClient();
    render(
      <QueryClientProvider client={client}>
        <Trigger
          fn={() =>
            Promise.reject(new Error("len242 locally handled test failure"))
          }
          onError={local}
        />
      </QueryClientProvider>,
    );
    await waitFor(() => expect(local).toHaveBeenCalled(), { timeout: 3000 });
    expect(reported).not.toContain("len242 locally handled test failure");
    unsub();
  });
});
