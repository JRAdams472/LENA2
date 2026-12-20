import 'package:material_ui/material_ui.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:integration_test/integration_test.dart';
import 'package:lena_mobile/main.dart' as app;

/// LEN-257 household-recipes mobile parity walk: runs on an emulator
/// against the seeded lena2shots stack after tools/wiki-shots/len257_seed.py.
///
///   flutter drive \
///     --driver=test_driver/integration_test.dart \
///     --target=integration_test/len257_walk_test.dart \
///     -d emulator-5554 \
///     --dart-define=LENA_API_URL=http://10.0.2.2/graphql \
///     --dart-define=LENA_DEBUG_ID_TOKEN=<member token>
///
/// Signs in as the household MEMBER (not admin) and walks the acceptance
/// path: list badges → private detail → submit → pending lock → rejected
/// reason → member create. Shots land in mobile-shots/.
void main() {
  final binding = IntegrationTestWidgetsFlutterBinding.ensureInitialized();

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

  Future<void> back(WidgetTester tester) async {
    await tester.binding.handlePopRoute();
    await tester.pump();
    await Future<void>.delayed(const Duration(milliseconds: 500));
    await tester.pump();
  }

  bool exists(Finder f) => f.evaluate().isNotEmpty;

  /// The list paginates and target rows sit below the fold — search is
  /// the deterministic path: filter by name, then tap the single hit.
  Future<bool> openRecipe(WidgetTester tester, String name) async {
    final field = find.byType(TextField).first;
    if (!exists(field)) {
      debugPrint('search field missing');
      return false;
    }
    await tester.enterText(field, name);
    await settle(tester, const Duration(seconds: 3));
    // find.text also matches the search field's own EditableText content,
    // so target the row's ListTile text specifically.
    final row = find.descendant(
        of: find.byType(ListTile), matching: find.text(name));
    if (!exists(row)) {
      debugPrint('search hit missing: $name');
      return false;
    }
    await tester.ensureVisible(row.first);
    await tester.pump();
    await tester.tap(row.first);
    await settle(tester, const Duration(seconds: 3));
    return true;
  }

  Future<bool> tapFirst(WidgetTester tester, Finder f, String label) async {
    if (exists(f)) {
      await tester.tap(f.first);
      return true;
    }
    debugPrint('tap target missing: $label');
    return false;
  }

  testWidgets('LEN-257 household recipes walk', (WidgetTester tester) async {
    app.main();
    await binding.convertFlutterSurfaceToImage();
    await shot(tester, 'p5-00-boot', const Duration(seconds: 10));

    // ── Recipes list — badge row states ────────────────────────────
    // Recipes lives under the More tab (mirrors the canonical walk).
    final moreTab = find.descendant(
      of: find.byType(BottomNavigationBar),
      matching: find.byIcon(Icons.more_horiz),
    );
    if (exists(moreTab)) {
      await tester.tap(moreTab);
      await settle(tester, const Duration(seconds: 2));
    }
    if (!await tapFirst(tester, find.text('Recipes'), 'recipes tile')) {
      debugPrint('recipes tile missing in More');
      return;
    }
    await shot(tester, 'p5-01-recipe-list-badges', const Duration(seconds: 6));

    // ── Private recipe detail: edit + submit affordances ───────────
    if (await openRecipe(tester, "Member's Weeknight Stir-Fry")) {
      await shot(tester, 'p5-02-private-detail-submit',
          const Duration(seconds: 5));

      // Submit for approval — the real mutation, end to end.
      if (await tapFirst(tester, find.text('Submit for public review'),
          'submit button')) {
        await shot(tester, 'p5-03-after-submit-pending-lock',
            const Duration(seconds: 5));
      }

      // Rescind so the walk is re-runnable — returns the recipe private.
      if (await tapFirst(
          tester, find.text('Rescind submission'), 'rescind button')) {
        await settle(tester);
        debugPrint('rescinded stir-fry submission');
      }
      await back(tester);
      await settle(tester, const Duration(seconds: 2));
    }

    // ── Pending recipe: edit locked ────────────────────────────────
    if (await openRecipe(tester, "Grandma's Dumpling Soup")) {
      await shot(tester, 'p5-04-pending-detail-locked',
          const Duration(seconds: 5));
      expect(find.textContaining('Awaiting admin review'), findsOneWidget,
          reason: 'pending lock notice should render');
      expect(find.byTooltip('Edit'), findsNothing,
          reason: 'pending recipes are edit-locked for members');
      await back(tester);
      await settle(tester, const Duration(seconds: 2));
    }

    // ── Rejected recipe: reason card ───────────────────────────────
    if (await openRecipe(tester, 'Quick Microwave Nachos')) {
      await shot(tester, 'p5-05-rejected-detail-reason',
          const Duration(seconds: 5));
      expect(find.textContaining('Needs precise measurements'), findsOneWidget,
          reason: 'rejection reason should render');
      await back(tester);
      await settle(tester, const Duration(seconds: 2));
    }

    // ── Member create flow: FAB → name → save ──────────────────────
    if (await tapFirst(
        tester, find.byType(FloatingActionButton), 'create FAB')) {
      await shot(tester, 'p5-06-create-form', const Duration(seconds: 3));
      // Name — the first TextField on the form.
      final nameField = find.byWidgetPredicate(
          (w) => w is TextField && w.decoration?.labelText == 'Name');
      if (exists(nameField)) {
        await tester.enterText(nameField.first, 'Emulator Walkthrough Pasta');
        await tester.pump();
      }
      // Ingredient — open the dropdown and pick the first real entry so
      // the required item line validates server-side. The menu opens in
      // an overlay, so settle generously before tapping its first item.
      final ingredientDrop = find.byWidgetPredicate((w) =>
          w is DropdownButtonFormField<String?> &&
          w.decoration.labelText == 'Ingredient');
      if (exists(ingredientDrop)) {
        await tester.scrollUntilVisible(ingredientDrop.first, 100,
            scrollable: find.byType(Scrollable).first);
        await tester.pump();
        await tester.tap(ingredientDrop.first);
        await settle(tester, const Duration(seconds: 2));
        final entries = find.byType(DropdownMenuItem<String?>);
        if (exists(entries)) {
          // The last entry is the overlay copy of the first menu item
          // when the field's own widget tree is empty.
          await tester.tap(entries.first);
          await settle(tester, const Duration(seconds: 1));
        } else {
          debugPrint('ingredient dropdown menu did not open');
        }
      }
      // Quantity + unit — empty quantity fails server validation before
      // anything else is even looked at.
      for (final label in ['Quantity', 'Unit']) {
        final f = find.byWidgetPredicate(
            (w) => w is TextField && w.decoration?.labelText == label);
        if (exists(f)) {
          await tester.scrollUntilVisible(f.first, 200,
              scrollable: find.byType(Scrollable).first);
          await tester.enterText(
              f.first, label == 'Quantity' ? '1' : 'each');
          await tester.pump();
        }
      }
      final instrField = find.byWidgetPredicate(
          (w) => w is TextField && w.decoration?.labelText == 'Instruction');
      if (exists(instrField)) {
        await tester.scrollUntilVisible(instrField.first, 200,
            scrollable: find.byType(Scrollable).first);
        await tester.enterText(instrField.first, 'Boil, drain, serve.');
        await tester.pump();
      }
      if (await tapFirst(tester, find.text('Save'), 'save button')) {
        await shot(tester, 'p5-07-created-detail', const Duration(seconds: 6));
      }
    }

    debugPrint('len257 walk complete');
  });
}
