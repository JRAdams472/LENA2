import 'dart:convert';

import 'package:material_ui/material_ui.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:graphql_flutter/graphql_flutter.dart';
import 'package:http/http.dart' as http;
import 'package:http/testing.dart';
import 'package:lena_mobile/screens/recipe_view_screen.dart';

Map<String, dynamic> _recipe({
  String? householdId,
  String status = 'approved',
  bool submittedByMe = false,
  String? rejectionReason,
}) => {
      '__typename': 'Recipe',
      'id': 'r1',
      'name': 'Roast Chicken',
      'householdId': householdId,
      'status': status,
      'submittedByMe': submittedByMe,
      'rejectionReason': rejectionReason,
      'items': [
        {
          '__typename': 'RecipeItem',
          'id': 'i1',
          'section': null,
          'displayOrder': 1,
          'quantity': 1.5,
          'unit': 'kg',
          'isOptional': false,
          'notes': null,
          'item': {'__typename': 'Item', 'id': 'it1', 'name': 'Whole chicken'},
          'ingredient': null,
        },
      ],
      'steps': [
        {
          '__typename': 'RecipeStep',
          'id': 's1',
          'stepNumber': 1,
          'instruction': 'Preheat the oven.',
          'durationMinutes': 10,
        },
      ],
    };

/// Harness routing by operation: the RecipeView query answers with the
/// given recipe/role; mutations answer with a success payload and are
/// recorded in [sent].
Widget _harness(
  Map<String, dynamic> recipe,
  String role,
  List<Map<String, dynamic>> sent,
) =>
    GraphQLProvider(
      client: ValueNotifier(GraphQLClient(
        link: HttpLink(
          'https://example.test/graphql',
          httpClient: MockClient((req) async {
            final body =
                jsonDecode(req.body) as Map<String, dynamic>;
            sent.add(body);
            final query = body['query'] as String;
            if (query.contains('submitRecipeForApproval')) {
              return http.Response(
                jsonEncode({
                  'data': {
                    'submitRecipeForApproval': {
                      '__typename': 'Recipe',
                      'id': 'r1',
                      'status': 'pending',
                    },
                  },
                }),
                200,
                headers: {'content-type': 'application/json'},
              );
            }
            if (query.contains('rescindRecipeSubmission')) {
              return http.Response(
                jsonEncode({
                  'data': {
                    'rescindRecipeSubmission': {
                      '__typename': 'Recipe',
                      'id': 'r1',
                      'status': 'private',
                    },
                  },
                }),
                200,
                headers: {'content-type': 'application/json'},
              );
            }
            return http.Response(
              jsonEncode({
                'data': {
                  '__typename': 'Query',
                  'recipe': recipe,
                  'me': {
                    '__typename': 'User',
                    'id': 'u1',
                    'role': role,
                  },
                },
              }),
              200,
              headers: {'content-type': 'application/json'},
            );
          }),
        ),
        cache: GraphQLCache(),
      )),
      child: const MaterialApp(home: RecipeViewScreen(recipeId: 'r1')),
    );

Future<void> _pump(
  WidgetTester tester,
  Map<String, dynamic> recipe,
  String role,
  List<Map<String, dynamic>> sent,
) async {
  tester.view.physicalSize = const Size(800, 3000);
  tester.view.devicePixelRatio = 1.0;
  addTearDown(tester.view.reset);
  await tester.pumpWidget(_harness(recipe, role, sent));
  await tester.pumpAndSettle();
}

void main() {
  group('canEditRecipe matrix', () {
    test('admins edit everything', () {
      expect(
          canEditRecipe(isAdmin: true, householdId: null, status: 'approved'),
          isTrue);
      expect(
          canEditRecipe(isAdmin: true, householdId: 'h1', status: 'pending'),
          isTrue);
    });

    test('members edit only owned non-pending recipes', () {
      // Public rows: members tweak rather than edit.
      expect(
          canEditRecipe(isAdmin: false, householdId: null, status: 'approved'),
          isFalse);
      // Owned private/rejected rows are editable.
      expect(
          canEditRecipe(isAdmin: false, householdId: 'h1', status: 'private'),
          isTrue);
      expect(
          canEditRecipe(isAdmin: false, householdId: 'h1', status: 'rejected'),
          isTrue);
      // Pending rows are edit-locked even for the owning household.
      expect(
          canEditRecipe(isAdmin: false, householdId: 'h1', status: 'pending'),
          isFalse);
    });
  });

  group('RecipeViewScreen', () {
    testWidgets('renders ingredients, steps, and the disclaimer caption',
        (tester) async {
      final sent = <Map<String, dynamic>>[];
      await _pump(tester, _recipe(), 'member', sent);

      expect(find.text('Roast Chicken'), findsOneWidget);
      expect(find.textContaining('Whole chicken'), findsOneWidget);
      expect(find.text('1. Preheat the oven.'), findsOneWidget);
      expect(
        find.textContaining("check the product's label"),
        findsOneWidget,
      );
    });

    testWidgets('public recipe: member gets no edit affordance, admin does',
        (tester) async {
      final sent = <Map<String, dynamic>>[];
      await _pump(tester, _recipe(), 'member', sent);
      expect(find.byTooltip('Edit'), findsNothing);
      expect(find.text('Submit for public review'), findsNothing);

      sent.clear();
      await _pump(tester, _recipe(), 'admin', sent);
      expect(find.byTooltip('Edit'), findsOneWidget);
    });

    testWidgets('owned private recipe: edit + private badge + submit action',
        (tester) async {
      final sent = <Map<String, dynamic>>[];
      await _pump(tester, _recipe(householdId: 'h1', status: 'private'),
          'member', sent);

      expect(find.byTooltip('Edit'), findsOneWidget);
      expect(find.text('Private to your household'), findsOneWidget);

      await tester.tap(find.text('Submit for public review'));
      await tester.pumpAndSettle();
      expect(
        sent.any(
            (b) => (b['query'] as String).contains('submitRecipeForApproval')),
        isTrue,
      );
    });

    testWidgets('pending recipe: edit locked, notice + rescind for submitter',
        (tester) async {
      final sent = <Map<String, dynamic>>[];
      await _pump(
          tester,
          _recipe(householdId: 'h1', status: 'pending', submittedByMe: true),
          'member',
          sent);

      expect(find.byTooltip('Edit'), findsNothing);
      expect(find.text('Pending review'), findsOneWidget);
      expect(find.textContaining('Awaiting admin review'), findsOneWidget);

      await tester.tap(find.text('Rescind submission'));
      await tester.pumpAndSettle();
      expect(
        sent.any((b) =>
            (b['query'] as String).contains('rescindRecipeSubmission')),
        isTrue,
      );
    });

    testWidgets('pending recipe: admin still gets the edit affordance',
        (tester) async {
      final sent = <Map<String, dynamic>>[];
      await _pump(tester, _recipe(householdId: 'h1', status: 'pending'),
          'admin', sent);
      expect(find.byTooltip('Edit'), findsOneWidget);
    });

    testWidgets('rejected recipe: reason card and resubmit action',
        (tester) async {
      final sent = <Map<String, dynamic>>[];
      await _pump(
          tester,
          _recipe(
              householdId: 'h1',
              status: 'rejected',
              rejectionReason: 'Needs precise measurements'),
          'member',
          sent);

      expect(find.text('Rejected — private'), findsOneWidget);
      expect(find.textContaining('Needs precise measurements'), findsOneWidget);
      expect(find.text('Submit for public review'), findsOneWidget);
      // Rejected recipes are editable again.
      expect(find.byTooltip('Edit'), findsOneWidget);
    });

    testWidgets('pending recipe for a non-submitter hides rescind',
        (tester) async {
      final sent = <Map<String, dynamic>>[];
      await _pump(
          tester,
          _recipe(householdId: 'h1', status: 'pending', submittedByMe: false),
          'member',
          sent);
      expect(find.text('Rescind submission'), findsNothing);
      expect(find.textContaining('Awaiting admin review'), findsOneWidget);
    });
  });
}
