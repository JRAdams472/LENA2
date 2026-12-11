import 'package:material_ui/material_ui.dart';
import 'package:graphql_flutter/graphql_flutter.dart';
import '../widgets/skeleton.dart';
import '../analytics/analytics.dart';
import '../graphql_utils.dart';

const String typesQuery = r'''
  query Types {
    types {
      id
      name
    }
  }
''';

const String countriesQuery = r'''
  query Countries {
    countries {
      id
      name
    }
  }
''';

const String regionsQuery = r'''
  query Regions($countryId: ID!) {
    regions(countryId: $countryId) {
      id
      name
    }
  }
''';

const String bottleQuery = r'''
  query Bottle($id: ID!) {
    bottle(id: $id) {
      id
      typeId
      countryId
      regionId
      vineyard
      vintageYear
      bottleSize
      abv
      acidity
      tanninLevel
      body
      sweetness
      oakIntegration
    }
  }
''';

const String createBottleMutation = r'''
  mutation CreateBottle($input: CreateBottleInput!) {
    createBottle(input: $input) {
      id
    }
  }
''';

const String submitBottleMutation = r'''
  mutation SubmitBottle($input: CreateBottleInput!) {
    submitBottle(input: $input) {
      id
      status
    }
  }
''';

const String updateBottleMutation = r'''
  mutation UpdateBottle($id: ID!, $input: UpdateBottleInput!) {
    updateBottle(id: $id, input: $input) {
      id
    }
  }
''';

const String meRoleQuery = r'''
  query MeRole {
    me {
      role
    }
  }
''';

class EditBottleScreen extends StatefulWidget {
  final String? bottleId;

  const EditBottleScreen({super.key, this.bottleId});

  @override
  State<EditBottleScreen> createState() => _EditBottleScreenState();
}

class _EditBottleScreenState extends State<EditBottleScreen> {
  final _vintageCtrl = TextEditingController();
  final _bottleSizeCtrl = TextEditingController(text: '750ml');
  final _vineyardCtrl = TextEditingController();
  final _abvCtrl = TextEditingController();
  final _acidityCtrl = TextEditingController();
  final _tanninCtrl = TextEditingController();
  final _bodyCtrl = TextEditingController();
  final _sweetnessCtrl = TextEditingController();

  String? _typeId;
  String? _countryId;
  String? _regionId;
  bool _oakIntegration = false;
  bool _isSaving = false;
  String? _error;
  String? _role;
  Object? _loadError;
  bool _loaded = false;
  List<Map<String, dynamic>> _types = [];
  List<Map<String, dynamic>> _countries = [];
  List<Map<String, dynamic>> _regions = [];

  @override
  void didChangeDependencies() {
    super.didChangeDependencies();
    if (!_loaded) {
      _loaded = true;
      _loadData();
    }
  }

  Future<void> _loadData() async {
    final client = GraphQLProvider.of(context).value;
    try {
      final typesResult =
          await client.query(QueryOptions(document: gql(typesQuery)));
      final countriesResult =
          await client.query(QueryOptions(document: gql(countriesQuery)));
      final meResult =
          await client.query(QueryOptions(document: gql(meRoleQuery)));

      if (!mounted) return;
      setState(() {
        _loadError = null;
        _role = meResult.data?['me']?['role'] as String?;
        _types = (typesResult.data?['types'] as List? ?? [])
            .cast<Map<String, dynamic>>();
        _countries = (countriesResult.data?['countries'] as List? ?? [])
            .cast<Map<String, dynamic>>();
      });
    } catch (e) {
      // A failed vocabulary load must not leave the skeleton spinning.
      if (mounted) setState(() => _loadError = e);
      return;
    }

    if (widget.bottleId != null) {
      recordView(client, 'bottle', widget.bottleId!);
      late final QueryResult<Object?> bottleResult;
      try {
        bottleResult = await client.query(
          QueryOptions(
            document: gql(bottleQuery),
            variables: {'id': widget.bottleId},
          ),
        );
      } catch (e) {
        if (mounted) setState(() => _loadError = e);
        return;
      }
      final bottle = bottleResult.data?['bottle'] as Map<String, dynamic>?;
      if (!mounted) return;
      if (bottle != null) {
        setState(() {
          _typeId = bottle['typeId'] as String?;
          _countryId = bottle['countryId'] as String?;
          _regionId = bottle['regionId'] as String?;
          _vintageCtrl.text = bottle['vintageYear']?.toString() ?? '';
          _bottleSizeCtrl.text = (bottle['bottleSize'] as String?) ?? '750ml';
          _vineyardCtrl.text = (bottle['vineyard'] as String?) ?? '';
          _abvCtrl.text = bottle['abv']?.toString() ?? '';
          _acidityCtrl.text = bottle['acidity']?.toString() ?? '';
          _tanninCtrl.text = bottle['tanninLevel']?.toString() ?? '';
          _bodyCtrl.text = bottle['body']?.toString() ?? '';
          _sweetnessCtrl.text = bottle['sweetness']?.toString() ?? '';
          _oakIntegration = (bottle['oakIntegration'] as bool?) ?? false;
        });
        await _loadRegions();
      }
    }
  }

  Future<void> _loadRegions() async {
    if (_countryId == null || _countryId!.isEmpty) {
      setState(() => _regions = []);
      return;
    }
    final client = GraphQLProvider.of(context).value;
    final result = await client.query(
      QueryOptions(
        document: gql(regionsQuery),
        variables: {'countryId': _countryId},
      ),
    );
    if (!mounted) return;
    setState(() {
      _regions =
          (result.data?['regions'] as List? ?? []).cast<Map<String, dynamic>>();
    });
  }

  @override
  void dispose() {
    _vintageCtrl.dispose();
    _bottleSizeCtrl.dispose();
    _vineyardCtrl.dispose();
    _abvCtrl.dispose();
    _acidityCtrl.dispose();
    _tanninCtrl.dispose();
    _bodyCtrl.dispose();
    _sweetnessCtrl.dispose();
    super.dispose();
  }

  Future<void> _save(BuildContext context) async {
    setState(() {
      _isSaving = true;
      _error = null;
    });
    try {
      final client = GraphQLProvider.of(context).value;
      final input = <String, dynamic>{
        'typeId': _typeId,
        'countryId': _countryId,
        'regionId': _regionId,
        'vintageYear': int.tryParse(_vintageCtrl.text),
        'bottleSize': _bottleSizeCtrl.text,
        'vineyard': _vineyardCtrl.text.isEmpty ? null : _vineyardCtrl.text,
        'abv': _abvCtrl.text.isEmpty ? null : double.tryParse(_abvCtrl.text),
        'acidity':
            _acidityCtrl.text.isEmpty ? null : int.tryParse(_acidityCtrl.text),
        'tanninLevel':
            _tanninCtrl.text.isEmpty ? null : int.tryParse(_tanninCtrl.text),
        'body': _bodyCtrl.text.isEmpty ? null : int.tryParse(_bodyCtrl.text),
        'sweetness': _sweetnessCtrl.text.isEmpty
            ? null
            : int.tryParse(_sweetnessCtrl.text),
        'oakIntegration': _oakIntegration,
      };
      if (widget.bottleId == null) {
        // createBottle is admin-only; members submit into the pending
        // moderation queue instead. A missing role (the Me query failed)
        // falls back to submit — harmless for admins, fatal the other way.
        if (_role == 'admin') {
          await mutateOrThrow(
              client,
              MutationOptions(
                document: gql(createBottleMutation),
                variables: {'input': input},
              ));
        } else {
          await mutateOrThrow(
              client,
              MutationOptions(
                document: gql(submitBottleMutation),
                variables: {'input': input},
              ));
          if (mounted) {
            ScaffoldMessenger.of(context).showSnackBar(
              const SnackBar(
                content: Text('Bottle submitted — pending admin review'),
              ),
            );
          }
        }
      } else {
        await mutateOrThrow(
            client,
            MutationOptions(
              document: gql(updateBottleMutation),
              variables: {'id': widget.bottleId, 'input': input},
            ));
      }
      if (mounted) Navigator.pop(context);
    } catch (e) {
      if (mounted) setState(() => _error = e.toString());
    } finally {
      if (mounted) setState(() => _isSaving = false);
    }
  }

  @override
  Widget build(BuildContext context) {
    final title = widget.bottleId == null ? 'Create Bottle' : 'Edit Bottle';
    if (_loadError != null) {
      return Scaffold(
        appBar: AppBar(title: Text(title)),
        body: Center(
          child: Column(
            mainAxisSize: MainAxisSize.min,
            children: [
              Text('Could not load: $_loadError', textAlign: TextAlign.center),
              const SizedBox(height: 8),
              TextButton.icon(
                onPressed: _loadData,
                icon: const Icon(Icons.refresh),
                label: const Text('Retry'),
              ),
            ],
          ),
        ),
      );
    }
    if (_types.isEmpty || _countries.isEmpty) {
      return Scaffold(
        appBar: AppBar(title: Text(title)),
        body: const SkeletonForm(),
      );
    }

    return Scaffold(
      appBar: AppBar(title: Text(title)),
      body: Padding(
        padding: const EdgeInsets.all(16.0),
        child: ListView(
          children: [
            DropdownButtonFormField<String?>(
              isExpanded: true,
              value: _typeId,
              decoration: const InputDecoration(
                  floatingLabelBehavior: FloatingLabelBehavior.always,
                  labelText: 'Type'),
              items: _types
                  .map((t) => DropdownMenuItem(
                        value: t['id'] as String,
                        child: Text(t['name'] as String),
                      ))
                  .toList(),
              onChanged: (v) => setState(() => _typeId = v),
            ),
            const SizedBox(height: 12),
            DropdownButtonFormField<String?>(
              isExpanded: true,
              value: _countryId,
              decoration: const InputDecoration(
                  floatingLabelBehavior: FloatingLabelBehavior.always,
                  labelText: 'Country'),
              items: _countries
                  .map((c) => DropdownMenuItem(
                        value: c['id'] as String,
                        child: Text(c['name'] as String),
                      ))
                  .toList(),
              onChanged: (v) async {
                setState(() {
                  _countryId = v;
                  _regionId = null;
                });
                await _loadRegions();
              },
            ),
            const SizedBox(height: 12),
            DropdownButtonFormField<String?>(
              isExpanded: true,
              value: _regionId,
              decoration: const InputDecoration(
                  floatingLabelBehavior: FloatingLabelBehavior.always,
                  labelText: 'Region'),
              items: _regions
                  .map((r) => DropdownMenuItem(
                        value: r['id'] as String,
                        child: Text(r['name'] as String),
                      ))
                  .toList(),
              onChanged: (v) => setState(() => _regionId = v),
            ),
            const SizedBox(height: 12),
            TextField(
              controller: _vintageCtrl,
              decoration: const InputDecoration(
                  floatingLabelBehavior: FloatingLabelBehavior.always,
                  labelText: 'Vintage year'),
              keyboardType: TextInputType.number,
            ),
            const SizedBox(height: 12),
            TextField(
              controller: _bottleSizeCtrl,
              decoration: const InputDecoration(
                  floatingLabelBehavior: FloatingLabelBehavior.always,
                  labelText: 'Bottle size'),
            ),
            const SizedBox(height: 12),
            TextField(
              controller: _vineyardCtrl,
              decoration: const InputDecoration(
                  floatingLabelBehavior: FloatingLabelBehavior.always,
                  labelText: 'Vineyard'),
            ),
            const SizedBox(height: 12),
            TextField(
              controller: _abvCtrl,
              decoration: const InputDecoration(
                  floatingLabelBehavior: FloatingLabelBehavior.always,
                  labelText: 'ABV'),
              keyboardType:
                  const TextInputType.numberWithOptions(decimal: true),
            ),
            const SizedBox(height: 12),
            TextField(
              controller: _acidityCtrl,
              decoration: const InputDecoration(
                  floatingLabelBehavior: FloatingLabelBehavior.always,
                  labelText: 'Acidity'),
              keyboardType: TextInputType.number,
            ),
            const SizedBox(height: 12),
            TextField(
              controller: _tanninCtrl,
              decoration: const InputDecoration(
                  floatingLabelBehavior: FloatingLabelBehavior.always,
                  labelText: 'Tannin level'),
              keyboardType: TextInputType.number,
            ),
            const SizedBox(height: 12),
            TextField(
              controller: _bodyCtrl,
              decoration: const InputDecoration(
                  floatingLabelBehavior: FloatingLabelBehavior.always,
                  labelText: 'Body'),
              keyboardType: TextInputType.number,
            ),
            const SizedBox(height: 12),
            TextField(
              controller: _sweetnessCtrl,
              decoration: const InputDecoration(
                  floatingLabelBehavior: FloatingLabelBehavior.always,
                  labelText: 'Sweetness'),
              keyboardType: TextInputType.number,
            ),
            const SizedBox(height: 12),
            CheckboxListTile(
              title: const Text('Oak integration'),
              value: _oakIntegration,
              onChanged: (v) => setState(() => _oakIntegration = v ?? false),
            ),
            if (_error != null) ...[
              const SizedBox(height: 12),
              Text(_error!,
                  style: TextStyle(color: Theme.of(context).colorScheme.error)),
            ],
            const SizedBox(height: 16),
            ElevatedButton(
              onPressed: _isSaving ? null : () => _save(context),
              child: _isSaving
                  ? const SizedBox(
                      height: 16,
                      width: 16,
                      child: CircularProgressIndicator(strokeWidth: 2),
                    )
                  : const Text('Save'),
            ),
          ],
        ),
      ),
    );
  }
}
