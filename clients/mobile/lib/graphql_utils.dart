import 'package:graphql_flutter/graphql_flutter.dart';

/// True when a mutation result represents a failure the user must see.
///
/// The cache normalizer appends `__typename` to selection sets on write;
/// since the mutation documents don't request it and the server doesn't
/// return it, every mutation result carries a [MismatchedDataStructureException]
/// (partial-data artifact) — so bare `result.hasException` is true even
/// when the mutation succeeded and `result.data` is fully valid. Judge by
/// payload validity instead:
///
/// * any GraphQL error from the server is a real failure;
/// * any link exception other than the partial-data artifact is a real
///   failure (network, parse, cache-misconfiguration);
/// * missing payload data is a failure even when the only exception is
///   the benign artifact.
bool mutationFailed(QueryResult<Object?> result) {
  final ex = result.exception;
  if (ex == null) return result.data == null;
  if (ex.graphqlErrors.isNotEmpty) return true;
  final link = ex.linkException;
  if (link == null) return result.data == null;
  if (link is MismatchedDataStructureException) return result.data == null;
  return true;
}

/// Inverse of [mutationFailed], for screens that branch on success.
bool mutationSucceeded(QueryResult<Object?> result) => !mutationFailed(result);

/// Best available user-facing message for a failed mutation: the server's
/// own GraphQL error message when present, otherwise [fallback].
String mutationErrorMessage(
  QueryResult<Object?> result, {
  String fallback = 'Request failed',
}) {
  final ex = result.exception;
  if (ex != null && ex.graphqlErrors.isNotEmpty) {
    return ex.graphqlErrors.first.message;
  }
  return fallback;
}

/// Runs a mutation and throws [QueryResult.exception] when it carries
/// one. `client.mutate` resolves failures instead of throwing, so a
/// discarded result makes a failed mutation look successful — screens
/// pop and snackbars claim "saved" on writes that never landed. Every
/// mutation goes through this unless the caller inspects the result
/// itself (partial-data handling, error-code branching).
///
/// Throws only for failures per [mutationFailed]: the partial-data
/// artifact the cache normalizer attaches to `__typename`-less responses
/// does not throw when the payload is valid.
Future<QueryResult<Object?>> mutateOrThrow(
  GraphQLClient client,
  MutationOptions<Object?> options,
) async {
  final result = await client.mutate(options);
  if (mutationFailed(result)) {
    throw result.exception ?? Exception('mutation failed');
  }
  return result;
}
