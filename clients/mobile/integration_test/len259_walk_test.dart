import 'dart:convert';
import 'dart:io';

import 'package:material_ui/material_ui.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:integration_test/integration_test.dart';
import 'package:lena_mobile/main.dart' as app;
import 'package:lena_mobile/screens/edit_recipe_screen.dart';

/// LEN-259 mobile editor pending-lock walk: proves on a real emulator
/// that the deep-link path into the editor (notification links, stale
/// navigation) shows the lock notice instead of the editable form when
/// a non-admin opens a pending household recipe.
///
/// Runs against the seeded lena2shots stack after len257_seed.py:
///
///   flutter drive \
///     --driver=test_driver/integration_test.dart \
///     --target=integration_test/len259_walk_test.dart \
///     -d emulator-5554 \
///     --dart-define=LENA_API_URL=http://10.0.2.2/graphql \
///     --dart-define=LENA_DEBUG_ID_TOKEN=<member token>
///
/// The editor is pushed directly onto the navigator — exactly what the
/// notification deep-link path (notification_links.dart) does.
void main() {
  final binding = IntegrationTestWidgetsFlutterBinding.ensureInitialized();

  const apiUrl = String.fromEnvironment('LENA_API_URL');
  const idToken = String.fromEnvironment('LENA_DEBUG_ID_TOKEN');

  Future<void> settle(WidgetTester tester,
      [Duration wait = const Duration(seconds: 4)]) async {
    final end = DateTime.now().add(wait);
    while (DateTime.now().isBefore(end)) {
      await tester.pump(const Duration(milliseconds: 100));
    }
  }

  Future<void> shot(WidgetTester tester, String name,
      [Duration wait = const Duration(seconds: 4)]) async {
    await settle(tester, wait);
    await binding.takeScreenshot(name);
    debugPrint('shot: $name');
  }

  bool exists(Finder f) => f.evaluate().isNotEmpty;

  /// Resolves the seeded pending recipe's id straight from the API so
  /// the walk survives re-seeding.
  Future<String?> pendingRecipeId(String name) async {
    final client = HttpClient();
    try {
      final req = await client.postUrl(Uri.parse(apiUrl));
      req.headers.contentType = ContentType.json;
      req.headers.add('Authorization', 'Bearer $idToken');
      req.write(jsonEncode({
        'query':
            'query { recipes(page: 1, pageSize: 5, search: "$name") { items { id name status } } }',
      }));
      final res = await req.close();
      final body = jsonDecode(await res.transform(utf8.decoder).join());
      final items = (body['data']?['recipes']?['items'] as List?) ?? [];
      for (final item in items) {
        if (item['name'] == name && item['status'] == 'pending') {
          return item['id'] as String;
        }
      }
      return null;
    } finally {
      client.close();
    }
  }

  testWidgets('LEN-259 editor pending-lock walk', (WidgetTester tester) async {
    app.main();
    await binding.convertFlutterSurfaceToImage();
    await settle(tester, const Duration(seconds: 10));

    final recipeId = await pendingRecipeId("Grandma's Dumpling Soup");
    expect(recipeId, isNotNull,
        reason: 'seeded pending recipe must exist (run len257_seed.py)');

    // Push the editor directly — the deep-link path. As a member on a
    // pending household recipe the lock notice must replace the form.
    final navContext = tester.element(find.byType(Navigator).first);
    Navigator.of(navContext).push(MaterialPageRoute<void>(
      builder: (_) => EditRecipeScreen(recipeId: recipeId),
    ));
    await shot(tester, 'p5-len259-editor-pending-lock',
        const Duration(seconds: 6));

    expect(find.text('Awaiting admin review'), findsOneWidget,
        reason: 'the lock notice replaces the editable form');
    expect(find.byType(TextField), findsNothing,
        reason: 'no editable fields may render behind the lock');
  });
}
