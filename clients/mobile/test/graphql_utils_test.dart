import 'package:flutter_test/flutter_test.dart';
import 'package:graphql_flutter/graphql_flutter.dart';
import 'package:lena_mobile/graphql_utils.dart';

// Regression coverage for LEN-149: the cache normalizer appends
// __typename to selection sets on write, but the server doesn't return
// it, so every mutation result carries a partial-data artifact.
// Success must be judged by payload validity, not bare hasException.

const _mutationDoc = '''
mutation TestWrite(\$id: ID!) {
  updateThing(id: \$id) {
    ok
  }
}
''';

class _MockLink extends Link {
  final Map<String, dynamic>? payload;
  final List<GraphQLError>? errors;
  _MockLink({this.payload, this.errors});

  @override
  Stream<Response> request(Request request, [forward]) {
    final body = <String, dynamic>{
      'data': payload == null ? null : {'updateThing': payload},
      if (errors != null)
        'errors': [for (final e in errors!) {'message': e.message}],
    };
    return Stream.value(Response(
      data: payload == null ? null : {'updateThing': payload},
      errors: errors,
      response: body,
    ));
  }
}

GraphQLClient _client(Link link) => GraphQLClient(
      link: link,
      cache: GraphQLCache(),
    );

MutationOptions<Object?> _opts() => MutationOptions(
      document: gql(_mutationDoc),
      variables: const {'id': '1'},
    );

void main() {
  group('mutationFailed / mutationSucceeded', () {
    test('valid payload without __typename is success despite the '
        'partial-data artifact the cache normalizer attaches', () async {
      final client = _client(_MockLink(payload: const {'ok': true}));
      final result = await client.mutate(_opts());

      // The artifact really is present — this is the false-positive the
      // old bare-hasException checks tripped on.
      expect(result.hasException, isTrue);
      expect(result.exception!.graphqlErrors, isEmpty);
      expect(result.data, isNotNull);

      expect(mutationFailed(result), isFalse);
      expect(mutationSucceeded(result), isTrue);
    });

    test('server graphql errors are failure even with data present', () async {
      final client = _client(_MockLink(
        payload: const {'ok': true},
        errors: const [GraphQLError(message: 'nope')],
      ));
      final result = await client.mutate(_opts());
      expect(mutationFailed(result), isTrue);
      expect(mutationSucceeded(result), isFalse);
      expect(mutationErrorMessage(result), 'nope');
    });

    test('missing payload data is failure', () async {
      final client = _client(_MockLink(payload: null));
      final result = await client.mutate(_opts());
      expect(result.data, isNull);
      expect(mutationFailed(result), isTrue);
      expect(mutationSucceeded(result), isFalse);
    });

    test('mutationErrorMessage falls back when no server message exists', () async {
      final client = _client(_MockLink(payload: null));
      final result = await client.mutate(_opts());
      expect(mutationErrorMessage(result), 'Request failed');
      expect(mutationErrorMessage(result, fallback: 'x'), 'x');
    });
  });

  group('mutateOrThrow', () {
    test('does not throw for valid payload lacking __typename', () async {
      final client = _client(_MockLink(payload: const {'ok': true}));
      final result = await mutateOrThrow(client, _opts());
      expect(result.data, isNotNull);
    });

    test('throws for server graphql errors', () async {
      final client = _client(_MockLink(
        payload: const {'ok': true},
        errors: const [GraphQLError(message: 'denied')],
      ));
      expect(
        () => mutateOrThrow(client, _opts()),
        throwsA(isA<OperationException>()),
      );
    });

    test('throws when payload data is missing', () async {
      final client = _client(_MockLink(payload: null));
      expect(
        () => mutateOrThrow(client, _opts()),
        throwsA(anything),
      );
    });
  });
}
