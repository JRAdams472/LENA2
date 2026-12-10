import 'dart:async';

import 'package:flutter/foundation.dart';
import 'package:material_ui/material_ui.dart';
import 'package:graphql_flutter/graphql_flutter.dart';
import 'package:mobile_scanner/mobile_scanner.dart';
import '../scan/upc_utils.dart';
import '../widgets/search_picker.dart';
import '../graphql_utils.dart';

const String itemByUpcQuery = r'''
  query ItemByUpc($code: String!) {
    itemByUpc(code: $code) {
      id
      name
      brand {
        id
        name
      }
      upc12
      upc14
      unit
      category {
        id
        name
      }
      ingredient {
        id
        name
      }
      householdIngredient {
        id
        name
      }
      nutrients {
        amount
        nutrient {
          id
          name
          unit
        }
      }
    }
  }
''';

const String ingredientsQuery = r'''
  query Ingredients($search: String) {
    ingredients(page: 1, pageSize: 25, search: $search) {
      items {
        id
        name
      }
    }
  }
''';

const String setHouseholdItemIngredientMutation = r'''
  mutation SetHouseholdItemIngredient($itemId: ID!, $ingredientId: ID) {
    setHouseholdItemIngredient(itemId: $itemId, ingredientId: $ingredientId)
  }
''';

const String incrementUserItemMutation = r'''
  mutation IncrementUserItem($itemId: ID!, $delta: Float!) {
    incrementUserItem(itemId: $itemId, delta: $delta) {
      id
      currentQty
    }
  }
''';

const String submitItemMutation = r'''
  mutation SubmitItem($input: CreateItemInput!) {
    submitItem(input: $input) {
      id
      name
    }
  }
''';

const String setItemNutrientsMutation = r'''
  mutation SetItemNutrients($itemId: ID!, $nutrients: [FoodNutrientInput!]!) {
    setItemNutrients(itemId: $itemId, nutrients: $nutrients) {
      amount
      nutrient { id name unit }
    }
  }
''';

/// Flat-list vocabularies for the submit form's pickers (LEN-175) — the
/// raw numeric ID fields they replace let users submit dangling ids.
const String scanCategoriesQuery = r'''
  query ScanCategories {
    categories {
      id
      name
    }
  }
''';

const String nutrientTypesQuery = r'''
  query NutrientTypes {
    nutrientTypes {
      id
      name
      unit
    }
  }
''';

/// Resolved ingredient for a catalog item: the household override wins over
/// the catalog link, matching the backend's resolution order.
Map<String, dynamic>? resolvedIngredientOf(Map<String, dynamic> item) {
  return (item['householdIngredient'] as Map<String, dynamic>?) ??
      (item['ingredient'] as Map<String, dynamic>?);
}

class ScanScreen extends StatefulWidget {
  const ScanScreen({super.key, @visibleForTesting this.debugScanUpcs});

  /// Comma-separated UPCs for the debug simulate-scan action; defaults to
  /// the LENA_DEBUG_SCAN_UPC dart-define. Inert in release builds.
  @visibleForTesting
  final String? debugScanUpcs;

  @override
  State<ScanScreen> createState() => _ScanScreenState();
}

class _ScanScreenState extends State<ScanScreen> {
  // Debug-only simulated scans (LEN-105): a comma-separated UPC list
  // passed via --dart-define=LENA_DEBUG_SCAN_UPC drives the real
  // detect->lookup pipeline from an app bar action, for emulator
  // screenshot walks and manual testing. kDebugMode is tree-shaken out
  // of release builds, so the action can never ship.
  static const _envScanUpcs = String.fromEnvironment(
    'LENA_DEBUG_SCAN_UPC',
    defaultValue: '',
  );

  String get _debugScanUpcs => widget.debugScanUpcs ?? _envScanUpcs;

  // autoStart is off: the MobileScanner widget calls controller.start()
  // unguarded on every (re)mount, which throws when a previous start is
  // still in flight on devices with slow/absent cameras. We drive
  // start/stop through the guarded helpers instead.
  final _scanner = MobileScannerController(autoStart: false);
  final _qtyCtrl = TextEditingController(text: '1');
  final _nameCtrl = TextEditingController();
  final _unitCtrl = TextEditingController();
  Map<String, dynamic>? _category;
  // Nutrient rows: a picked nutrient type map plus an amount field —
  // the picker's selection lives in the row, so no raw id is ever typed.
  final List<Map<String, dynamic>> _nutrientRows = [];
  // Cancellable post-success reset (LEN-175) — a bare Future.delayed
  // fired _reset even after dispose, restarting a disposed scanner.
  Timer? _resetTimer;

  bool _isLoading = false;
  String? _upc;
  Map<String, dynamic>? _foundItem;
  bool _showSubmit = false;
  String? _message;
  String? _error;

  @override
  void initState() {
    super.initState();
    _startScanner();
  }

  void _addNutrient() {
    setState(() {
      _nutrientRows.add({
        'nutrient': null,
        'amount': TextEditingController(),
      });
    });
  }

  void _removeNutrient(int index) {
    final row = _nutrientRows.removeAt(index);
    (row['amount'] as TextEditingController?)?.dispose();
    setState(() {});
  }

  /// Camera controllers on devices with no usable camera can sit in
  /// "initializing" indefinitely — start/stop then throw
  /// MobileScannerException. Swallow it: autoStart still lands the
  /// scanner when a real camera comes up.
  Future<void> _stopScanner() async {
    try {
      await _scanner.stop();
    } on MobileScannerException catch (_) {}
  }

  Future<void> _startScanner() async {
    try {
      await _scanner.start();
    } on MobileScannerException catch (_) {}
  }

  Future<void> _onDetect(BarcodeCapture capture) async {
    final raw = capture.barcodes.firstOrNull?.rawValue;
    if (raw == null || raw.isEmpty) return;

    final normalized = normalizeUpc(raw);
    if (normalized == null) {
      setState(() {
        _error = 'Unsupported barcode: $raw';
      });
      return;
    }

    await _stopScanner();
    _lookup(normalized);
  }

  Future<void> _lookup(String code) async {
    // The detect path reaches here after `await _stopScanner` — the
    // screen may have been popped while the camera released.
    if (!mounted) return;
    setState(() {
      _isLoading = true;
      _error = null;
      _message = null;
    });

    final client = GraphQLProvider.of(context).value;
    final result = await client.query(
      QueryOptions(
        document: gql(itemByUpcQuery),
        variables: {'code': code},
        fetchPolicy: FetchPolicy.networkOnly,
      ),
    );

    if (!mounted) return;

    setState(() {
      _isLoading = false;
      _upc = code;
      if (result.hasException) {
        _error = result.exception.toString();
      } else if (result.data?['itemByUpc'] == null) {
        _showSubmit = true;
        _foundItem = null;
      } else {
        _foundItem = result.data?['itemByUpc'] as Map<String, dynamic>;
        _showSubmit = false;
      }
    });
  }

  Future<void> _adjustInventory(bool add) async {
    if (_foundItem == null) return;
    final qty = double.tryParse(_qtyCtrl.text) ?? 0;
    if (qty <= 0) return;

    final delta = add ? qty : -qty;
    final client = GraphQLProvider.of(context).value;
    final id = _foundItem!['id'] as String;

    setState(() => _isLoading = true);
    final result = await client.mutate(
      MutationOptions(
        document: gql(incrementUserItemMutation),
        variables: {'itemId': id, 'delta': delta},
      ),
    );

    if (!mounted) return;
    setState(() => _isLoading = false);

    if (mutationFailed(result)) {
      setState(() => _error = mutationErrorMessage(result));
    } else {
      final action = add ? 'added' : 'removed';
      setState(() {
        _message = '${_foundItem!['name']} $action to pantry.';
        _error = null;
      });
      _resetAfterDelay();
    }
  }

  Future<void> _submitItem() async {
    final name = _nameCtrl.text.trim();
    final unit = _unitCtrl.text.trim();
    final category = _category;

    if (name.isEmpty || unit.isEmpty || category == null || _upc == null) {
      setState(() => _error = 'Please fill in name, unit, and category.');
      return;
    }

    final input = <String, dynamic>{
      'name': name,
      'unit': unit,
      'categoryId': category['id'],
      'brandId': null,
    };

    if (_upc!.length == 12) {
      input['upc12'] = _upc;
      input['upc14'] = null;
    } else if (_upc!.length == 14) {
      input['upc12'] = null;
      input['upc14'] = _upc;
    }

    final client = GraphQLProvider.of(context).value;
    setState(() => _isLoading = true);
    final result = await client.mutate(
      MutationOptions(
        document: gql(submitItemMutation),
        variables: {'input': input},
      ),
    );

    if (!mounted) return;
    setState(() => _isLoading = false);

    if (mutationFailed(result)) {
      setState(() => _error = mutationErrorMessage(result));
      return;
    }

    final itemId = (result.data?['submitItem']?['id'] as String?) ?? '';
    final nutrients = _nutrientRows
        .where((row) =>
            row['nutrient'] != null &&
            (row['amount'] as TextEditingController).text.trim().isNotEmpty)
        .map((row) => {
              'nutrientId': (row['nutrient'] as Map<String, dynamic>)['id'],
              'amount': double.tryParse(
                      (row['amount'] as TextEditingController).text.trim()) ??
                  0,
            })
        .toList();

    if (nutrients.isNotEmpty && itemId.isNotEmpty) {
      final nutrientResult = await client.mutate(
        MutationOptions(
          document: gql(setItemNutrientsMutation),
          variables: {
            'itemId': itemId,
            'nutrients': nutrients,
          },
        ),
      );

      if (!mounted) return;

      if (mutationFailed(nutrientResult)) {
        setState(() => _error = nutrientResult.exception.toString());
        return;
      }
    }

    setState(() {
      _message = '$name submitted for approval.';
      _error = null;
      _showSubmit = false;
    });
    _resetAfterDelay();
  }

  void _clearNutrients() {
    for (final row in _nutrientRows) {
      (row['amount'] as TextEditingController?)?.dispose();
    }
    _nutrientRows.clear();
  }

  void _reset() {
    if (!mounted) return;
    _resetTimer?.cancel();
    _resetTimer = null;
    _qtyCtrl.text = '1';
    _nameCtrl.clear();
    _unitCtrl.clear();
    _category = null;
    _clearNutrients();
    setState(() {
      _foundItem = null;
      _showSubmit = false;
      _upc = null;
      _message = null;
      _error = null;
    });
    _startScanner();
  }

  void _resetAfterDelay() {
    _resetTimer?.cancel();
    _resetTimer = Timer(const Duration(seconds: 2), _reset);
  }

  /// Debug-only (LEN-105): offers each LENA_DEBUG_SCAN_UPC entry as a
  /// chooser and feeds the pick through the same normalize/stop/lookup
  /// path a real BarcodeCapture takes. Never built in release.
  Future<void> _simulateScanPrompt() async {
    final codes = _debugScanUpcs
        .split(',')
        .map((s) => s.trim())
        .where((s) => s.isNotEmpty)
        .toList();
    if (codes.isEmpty) return;
    final code = await showDialog<String>(
      context: context,
      builder: (dialogContext) => SimpleDialog(
        title: const Text('Simulate scan'),
        children: [
          for (final c in codes)
            SimpleDialogOption(
              onPressed: () => Navigator.of(dialogContext).pop(c),
              child: Text(c),
            ),
        ],
      ),
    );
    if (code == null || !mounted) return;
    final normalized = normalizeUpc(code);
    if (normalized == null) {
      setState(() => _error = 'Bad debug UPC: $code');
      return;
    }
    await _stopScanner();
    await _lookup(normalized);
  }

  @override
  void dispose() {
    _resetTimer?.cancel();
    _scanner.dispose();
    _qtyCtrl.dispose();
    _nameCtrl.dispose();
    _unitCtrl.dispose();
    _clearNutrients();
    super.dispose();
  }

  @override
  Widget build(BuildContext context) {
    return Scaffold(
      appBar: AppBar(
        title: const Text('Scan Item'),
        actions: [
          if (kDebugMode && _debugScanUpcs.isNotEmpty)
            IconButton(
              icon: const Icon(Icons.developer_mode),
              tooltip: 'Simulate scan (debug)',
              onPressed: _simulateScanPrompt,
            ),
        ],
      ),
      body: _body(),
    );
  }

  Widget _body() {
    if (_isLoading) {
      return const Center(child: CircularProgressIndicator());
    }
    if (_foundItem != null) {
      return _foundView();
    }
    if (_showSubmit) {
      return _submitView();
    }
    return _scannerView();
  }

  Widget _scannerView() {
    return Stack(
      children: [
        MobileScanner(
          controller: _scanner,
          onDetect: _onDetect,
          errorBuilder: _scannerError,
        ),
        Align(
          alignment: Alignment.bottomCenter,
          child: Padding(
            padding: const EdgeInsets.all(24.0),
            child: Container(
              padding: const EdgeInsets.all(16.0),
              decoration: BoxDecoration(
                color: Theme.of(context).colorScheme.scrim,
                borderRadius: BorderRadius.circular(8.0),
              ),
              child: Column(
                mainAxisSize: MainAxisSize.min,
                children: [
                  Text(
                    'Center a barcode in the camera view',
                    style:
                        TextStyle(color: Theme.of(context).colorScheme.surface),
                  ),
                  if (_error != null)
                    Padding(
                      padding: const EdgeInsets.only(top: 8.0),
                      child: Text(
                        _error!,
                        style: TextStyle(
                            color:
                                Theme.of(context).colorScheme.errorContainer),
                      ),
                    ),
                ],
              ),
            ),
          ),
        ),
      ],
    );
  }

  /// Camera errors get an in-context explanation instead of the plugin's
  /// bare error widget — a denied permission reads as a dead screen during
  /// store review otherwise.
  Widget _scannerError(BuildContext context, MobileScannerException error) {
    final denied = error.errorCode == MobileScannerErrorCode.permissionDenied;
    return Center(
      child: Padding(
        padding: const EdgeInsets.all(24.0),
        child: Column(
          mainAxisSize: MainAxisSize.min,
          children: [
            Icon(
              denied ? Icons.no_photography_outlined : Icons.videocam_off,
              size: 48,
            ),
            const SizedBox(height: 16),
            Text(
              denied
                  ? 'Camera access is off. Enable it in your device '
                      'settings to scan barcodes.'
                  : 'The camera is unavailable on this device.',
              textAlign: TextAlign.center,
            ),
          ],
        ),
      ),
    );
  }

  Map<String, dynamic>? _resolvedIngredient() {
    final item = _foundItem;
    if (item == null) return null;
    return resolvedIngredientOf(item);
  }

  /// Post-scan link prompt: when a UPC hit has no resolved ingredient, offer
  /// to bind one via the household override so recipes and grocery lists can
  /// talk about the generic ingredient instead of this brand.
  Future<void> _promptIngredientLink() async {
    if (_foundItem == null) return;
    final client = GraphQLProvider.of(context).value;
    final searchCtrl = TextEditingController();
    List<Map<String, dynamic>> results = [];

    final picked = await showDialog<Map<String, dynamic>>(
      context: context,
      builder: (dialogContext) => StatefulBuilder(
        builder: (context, setDialogState) {
          Future<void> search(String term) async {
            final result = await client.query(QueryOptions(
              document: gql(ingredientsQuery),
              variables: {'search': term.isEmpty ? null : term},
            ));
            setDialogState(() {
              results = (result.data?['ingredients']?['items'] as List? ?? [])
                  .cast<Map<String, dynamic>>();
            });
          }

          if (results.isEmpty && searchCtrl.text.isEmpty) {
            search('');
          }

          return AlertDialog(
            title: const Text('Link ingredient'),
            content: SizedBox(
              width: double.maxFinite,
              child: Column(
                mainAxisSize: MainAxisSize.min,
                children: [
                  const Text(
                    'What generic ingredient is this item? Recipes and '
                    'grocery lists will group it accordingly.',
                  ),
                  const SizedBox(height: 12),
                  TextField(
                    controller: searchCtrl,
                    decoration: const InputDecoration(
                      labelText: 'Search ingredients',
                      prefixIcon: Icon(Icons.search),
                    ),
                    onChanged: search,
                  ),
                  const SizedBox(height: 8),
                  Flexible(
                    child: ListView(
                      shrinkWrap: true,
                      children: [
                        for (final ing in results)
                          ListTile(
                            title: Text(ing['name'] as String? ?? ''),
                            onTap: () => Navigator.of(dialogContext).pop(ing),
                          ),
                      ],
                    ),
                  ),
                ],
              ),
            ),
            actions: [
              TextButton(
                onPressed: () => Navigator.of(dialogContext).pop(),
                child: const Text('Cancel'),
              ),
            ],
          );
        },
      ),
    );
    searchCtrl.dispose();

    if (picked == null || !mounted) return;

    final itemId = _foundItem!['id'] as String;
    final result = await client.mutate(MutationOptions(
      document: gql(setHouseholdItemIngredientMutation),
      variables: {'itemId': itemId, 'ingredientId': picked['id']},
    ));
    if (!mounted) return;
    if (mutationFailed(result)) {
      setState(() => _error = mutationErrorMessage(result));
      return;
    }
    setState(() {
      _foundItem = {
        ..._foundItem!,
        'householdIngredient': picked,
      };
      _message = "Linked to ${picked['name']}.";
    });
  }

  Widget _foundView() {
    final item = _foundItem!;
    final name = item['name'] as String? ?? 'Unknown';
    final brand = (item['brand'] as Map<String, dynamic>?)?['name'] as String?;
    final unit = item['unit'] as String? ?? '';
    final upc =
        item['upc12'] as String? ?? item['upc14'] as String? ?? _upc ?? '';
    final resolved = _resolvedIngredient();
    final isOverride = item['householdIngredient'] != null;

    return SingleChildScrollView(
      padding: const EdgeInsets.all(24.0),
      child: Column(
        crossAxisAlignment: CrossAxisAlignment.start,
        children: [
          Text(name, style: Theme.of(context).textTheme.headlineSmall),
          if (brand != null && brand.isNotEmpty) Text('Brand: $brand'),
          Text('Unit: $unit'),
          Text('UPC: $upc'),
          const SizedBox(height: 8),
          if (resolved != null)
            Text(
              'Ingredient: ${resolved['name']}${isOverride ? ' (household)' : ''}',
              style: TextStyle(color: Theme.of(context).colorScheme.primary),
            )
          else
            TextButton.icon(
              onPressed: _promptIngredientLink,
              icon: const Icon(Icons.link),
              label: const Text('Link ingredient'),
            ),
          const SizedBox(height: 24),
          TextField(
            controller: _qtyCtrl,
            decoration: const InputDecoration(labelText: 'Quantity'),
            keyboardType: const TextInputType.numberWithOptions(decimal: true),
          ),
          const SizedBox(height: 16),
          Row(
            children: [
              Expanded(
                child: FilledButton(
                  onPressed: () => _adjustInventory(true),
                  child: const Text('Add to Pantry'),
                ),
              ),
              const SizedBox(width: 16),
              Expanded(
                child: FilledButton.tonal(
                  onPressed: () => _adjustInventory(false),
                  child: const Text('Remove from Pantry'),
                ),
              ),
            ],
          ),
          const SizedBox(height: 16),
          Center(
            child: TextButton(
              onPressed: _reset,
              child: const Text('Scan another'),
            ),
          ),
          if (_message != null)
            Padding(
              padding: const EdgeInsets.only(top: 16.0),
              child: Center(
                child: Text(
                  _message!,
                  style:
                      TextStyle(color: Theme.of(context).colorScheme.primary),
                ),
              ),
            ),
          if (_error != null)
            Padding(
              padding: const EdgeInsets.only(top: 16.0),
              child: Center(
                child: Text(
                  _error!,
                  style: TextStyle(color: Theme.of(context).colorScheme.error),
                ),
              ),
            ),
        ],
      ),
    );
  }

  Widget _submitView() {
    return SingleChildScrollView(
      padding: const EdgeInsets.all(24.0),
      child: Column(
        crossAxisAlignment: CrossAxisAlignment.start,
        children: [
          Text(
            'Item not found',
            style: Theme.of(context).textTheme.headlineSmall,
          ),
          Text('UPC: $_upc'),
          const SizedBox(height: 16),
          const Text(
            'Submit this item for admin approval. Add optional nutrients below.',
          ),
          const SizedBox(height: 16),
          TextField(
            controller: _nameCtrl,
            decoration: const InputDecoration(labelText: 'Item name'),
          ),
          const SizedBox(height: 12),
          TextField(
            controller: _unitCtrl,
            decoration: const InputDecoration(labelText: 'Unit (e.g., oz, lb)'),
          ),
          const SizedBox(height: 12),
          SearchPickerField(
            label: 'Category',
            displayText: (_category?['name'] as String?) ?? '',
            hintText: 'Select a category',
            sheetTitle: 'Search categories',
            document: scanCategoriesQuery,
            connectionField: 'categories',
            isFlatList: true,
            searchEntityType: 'category',
            variablesFor: (_) => const {},
            itemLabel: (c) => c['name'] as String? ?? '',
            onChanged: (c) => setState(() => _category = c),
          ),
          const SizedBox(height: 24),
          Text('Nutrients (optional)',
              style: Theme.of(context).textTheme.titleMedium),
          ..._nutrientRows.asMap().entries.map((entry) {
            final index = entry.key;
            final row = entry.value;
            final nutrient = row['nutrient'] as Map<String, dynamic>?;
            return Row(
              children: [
                Expanded(
                  flex: 2,
                  child: SearchPickerField(
                    label: 'Nutrient',
                    displayText: (nutrient?['name'] as String?) ?? '',
                    hintText: 'Select',
                    sheetTitle: 'Search nutrients',
                    document: nutrientTypesQuery,
                    connectionField: 'nutrientTypes',
                    isFlatList: true,
                    searchEntityType: 'nutrient',
                    variablesFor: (_) => const {},
                    itemLabel: (n) =>
                        '${n['name']}${n['unit'] != null ? ' (${n['unit']})' : ''}',
                    onChanged: (n) => setState(() => row['nutrient'] = n),
                  ),
                ),
                const SizedBox(width: 8),
                Expanded(
                  child: TextField(
                    controller: row['amount'] as TextEditingController?,
                    decoration: const InputDecoration(
                      labelText: 'Amount',
                    ),
                    keyboardType:
                        const TextInputType.numberWithOptions(decimal: true),
                  ),
                ),
                IconButton(
                  icon: const Icon(Icons.delete),
                  onPressed: () => _removeNutrient(index),
                ),
              ],
            );
          }),
          TextButton.icon(
            onPressed: _addNutrient,
            icon: const Icon(Icons.add),
            label: const Text('Add nutrient'),
          ),
          const SizedBox(height: 24),
          Row(
            children: [
              Expanded(
                child: FilledButton(
                  onPressed: _submitItem,
                  child: const Text('Submit for approval'),
                ),
              ),
              const SizedBox(width: 16),
              TextButton(
                onPressed: _reset,
                child: const Text('Cancel'),
              ),
            ],
          ),
          if (_message != null)
            Padding(
              padding: const EdgeInsets.only(top: 16.0),
              child: Center(
                child: Text(
                  _message!,
                  style:
                      TextStyle(color: Theme.of(context).colorScheme.primary),
                ),
              ),
            ),
          if (_error != null)
            Padding(
              padding: const EdgeInsets.only(top: 16.0),
              child: Center(
                child: Text(
                  _error!,
                  style: TextStyle(color: Theme.of(context).colorScheme.error),
                ),
              ),
            ),
        ],
      ),
    );
  }
}
