package billingdatasource

import (
	"encoding/json"
	"io"
	"maps"
	"net/http"
	"net/http/httptest"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/resource"

	"github.com/costory-io/costory-terraform/internal/costoryapi"
	"github.com/costory-io/costory-terraform/internal/provider/prototest"
)

const tableURI = "proj.raw.ds-1"

// fakeAPI holds one datasource. It records every request that changes it.
type fakeAPI struct {
	datasource map[string]any
	refusal    string
	patches    []map[string]any
	others     []string
}

func (f *fakeAPI) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path != "/terraform/billingDatasources/ds-1" {
		f.others = append(f.others, r.Method+" "+r.URL.Path)
		w.WriteHeader(http.StatusNotFound)
		return
	}
	switch r.Method {
	case http.MethodGet:
	case http.MethodPatch:
		body, _ := io.ReadAll(r.Body)
		var patch map[string]any
		_ = json.Unmarshal(body, &patch)
		f.patches = append(f.patches, patch)
		if f.refusal != "" {
			w.WriteHeader(http.StatusBadRequest)
			_, _ = w.Write([]byte(f.refusal))
			return
		}
		for _, field := range []string{"clientId", "tenantId"} {
			if value, sent := patch[field]; sent {
				f.datasource[field] = value
			}
		}
	default:
		f.others = append(f.others, r.Method+" "+r.URL.Path)
		w.WriteHeader(http.StatusInternalServerError)
		return
	}
	_ = json.NewEncoder(w).Encode(f.datasource)
}

type datasourceCase struct {
	create func() resource.Resource
	// config holds the attributes besides the name.
	config prototest.Object
	// credentials maps the attributes that change in place to their API fields.
	credentials map[string]string
	apiType     string
	// replacedBy is an attribute that still replaces the datasource.
	replacedBy string
	// computed holds the computed attributes besides id and status.
	computed prototest.Object
}

var withTable = prototest.Object{"bq_table_uri": tableURI}

var datasourceCases = map[string]datasourceCase{
	"aiven": {
		create: NewAivenResource, apiType: "Aiven", computed: withTable, replacedBy: "organization_id",
		config:      prototest.Object{"api_secret": "old", "organization_id": "org"},
		credentials: map[string]string{"api_secret": "apiSecret"},
	},
	"anthropic": {
		create: NewAnthropicResource, apiType: "Anthropic", computed: withTable, replacedBy: "start_date",
		config:      prototest.Object{"admin_api_key": "old", "start_date": "2026-01-01"},
		credentials: map[string]string{"admin_api_key": "adminApiKey"},
	},
	"anthropic_claude_ai": {
		create: NewAnthropicClaudeAiResource, apiType: "AnthropicClaudeAi", computed: withTable, replacedBy: "account_name",
		config:      prototest.Object{"analytics_api_key": "old", "account_name": "acme"},
		credentials: map[string]string{"analytics_api_key": "analyticsApiKey"},
	},
	"clickhouse_cloud": {
		create: NewClickHouseCloudResource, apiType: "ClickHouseCloud", computed: withTable, replacedBy: "organization_id",
		config:      prototest.Object{"key_id": "old", "key_secret": "old", "organization_id": "org"},
		credentials: map[string]string{"key_id": "keyId", "key_secret": "keySecret"},
	},
	"cloudflare": {
		create: NewCloudflareResource, apiType: "Cloudflare", computed: withTable, replacedBy: "account_id",
		config:      prototest.Object{"api_token": "old", "account_id": "account"},
		credentials: map[string]string{"api_token": "apiToken"},
	},
	"confluent": {
		create: NewConfluentResource, apiType: "CONFLUENT", computed: withTable,
		config:      prototest.Object{"api_key": "old", "api_secret": "old"},
		credentials: map[string]string{"api_key": "apiKey", "api_secret": "apiSecret"},
	},
	"cursor": {
		create: NewCursorResource, apiType: "Cursor", computed: withTable, replacedBy: "start_date",
		config:      prototest.Object{"admin_api_key": "old", "start_date": "2026-01-01"},
		credentials: map[string]string{"admin_api_key": "adminApiKey"},
	},
	"datadog": {
		create: NewDatadogResource, apiType: "Datadog", replacedBy: "region",
		computed:    prototest.Object{"bq_table_uri": tableURI, "integration_id": "integration-1"},
		config:      prototest.Object{"api_key": "old", "application_key": "old", "region": "datadoghq.eu"},
		credentials: map[string]string{"api_key": "apiKey", "application_key": "applicationKey"},
	},
	"elastic_cloud": {
		create: NewElasticCloudResource, apiType: "ElasticCloud", computed: withTable, replacedBy: "organization_id",
		config:      prototest.Object{"api_key": "old", "organization_id": "org"},
		credentials: map[string]string{"api_key": "apiKey"},
	},
	"openai": {
		create: NewOpenAIResource, apiType: "OpenAI", computed: withTable, replacedBy: "start_date",
		config:      prototest.Object{"admin_api_key": "old", "start_date": "2026-01-01"},
		credentials: map[string]string{"admin_api_key": "adminApiKey"},
	},
	"scaleway": {
		create: NewScalewayResource, apiType: "Scaleway", computed: withTable, replacedBy: "organization_id",
		config:      prototest.Object{"secret_key": "old", "access_key": "old", "organization_id": "org"},
		credentials: map[string]string{"secret_key": "secretKey", "access_key": "accessKey"},
	},
	"azure": {
		create: NewAzureResource, apiType: "Azure", replacedBy: "storage_account_name",
		config: prototest.Object{
			"client_id": "old", "tenant_id": "old", "storage_account_name": "account",
			"container_name": "exports", "actuals_path": "actuals", "amortized_path": "amortized",
		},
		credentials: map[string]string{"client_id": "clientId", "tenant_id": "tenantId"},
	},
	"aws":             {create: NewAWSResource, config: prototest.Object{"bucket_name": "b", "role_arn": "r", "prefix": "p"}, replacedBy: "bucket_name"},
	"gcp":             {create: NewGCPResource, config: prototest.Object{"bq_uri": "p.d.t"}, replacedBy: "bq_uri"},
	"gcp_cud_export":  {create: NewGCPCUDExportResource, config: prototest.Object{"bq_table_path": "p.d.t"}, replacedBy: "bq_table_path"},
	"custom_bigquery": {create: NewCustomBigQueryResource, config: prototest.Object{"bq_table_path": "p.d.t"}, replacedBy: "bq_table_path"},
	"snowflake":       {create: NewSnowflakeResource, config: prototest.Object{"integration_id": "i"}, replacedBy: "integration_id"},
}

// start returns a datasource that exists in Costory and in the state.
func start(t *testing.T, test datasourceCase) (*prototest.Resource, *fakeAPI, prototest.Object) {
	t.Helper()
	api := &fakeAPI{datasource: map[string]any{
		"id": "ds-1", "name": "Billing", "status": "ACTIVE", "clientId": "old", "tenantId": "old",
	}}
	if test.apiType != "Azure" {
		api.datasource["type"] = test.apiType
	}
	if test.computed["bq_table_uri"] != nil {
		api.datasource["bqTableUri"] = tableURI
	}
	if test.computed["integration_id"] != nil {
		api.datasource["integrationId"] = "integration-1"
	}
	server := httptest.NewServer(api)
	t.Cleanup(server.Close)

	config := maps.Clone(test.config)
	config["name"] = "Billing"
	state := maps.Clone(config)
	maps.Copy(state, test.computed)
	state["id"], state["status"] = "ds-1", "ACTIVE"
	r := prototest.New(t, costoryapi.NewClient(server.URL, "tok", server.Client()), test.create)
	r.SetState(state)
	return r, api, config
}

func TestNewCredentialsUpdateInPlace(t *testing.T) {
	t.Parallel()
	for name, test := range datasourceCases {
		if test.credentials == nil {
			continue
		}
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			r, api, config := start(t, test)
			want := map[string]any{"type": test.apiType}
			for attribute, field := range test.credentials {
				config[attribute] = "new"
				want[field] = "new"
			}

			planned, changed, err := r.Plan(config)
			if err != nil || !changed || r.Replaces != nil {
				t.Fatalf("changed=%v replaces=%v err=%v, want an update in place", changed, r.Replaces, err)
			}
			for attribute, value := range test.computed {
				if planned[attribute] != value {
					t.Fatalf("%s is planned as %v, want it kept", attribute, planned[attribute])
				}
			}
			if planned["id"] != "ds-1" {
				t.Fatalf("id is planned as %v", planned["id"])
			}

			if err := r.Apply(config); err != nil {
				t.Fatal(err)
			}
			if len(api.patches) != 1 || !reflect.DeepEqual(api.patches[0], want) || api.others != nil {
				t.Fatalf("requests: %v %v, want %v", api.patches, api.others, want)
			}
			if err := r.Refresh(); err != nil {
				t.Fatal(err)
			}
			if _, changed, err := r.Plan(config); err != nil || changed {
				t.Fatalf("second plan: changed=%v err=%v", changed, err)
			}
		})
	}
}

func TestRefusedCredentialsKeepTheState(t *testing.T) {
	t.Parallel()
	for name, test := range datasourceCases {
		if test.credentials == nil {
			continue
		}
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			r, api, config := start(t, test)
			api.refusal = `{"error":"CREDENTIALS","reason":"The key has no billing access"}`
			for attribute := range test.credentials {
				config[attribute] = "new"
			}
			before := r.State()
			err := r.Apply(config)
			if err == nil || !strings.Contains(err.Error(), "The key has no billing access") {
				t.Fatalf("unexpected error: %v", err)
			}
			if !reflect.DeepEqual(r.State(), before) {
				t.Fatalf("state changed to %v", r.State())
			}
			if _, changed, _ := r.Plan(config); !changed {
				t.Fatal("the next plan must try again")
			}
		})
	}
}

func TestRenameIsRefused(t *testing.T) {
	t.Parallel()
	for name, test := range datasourceCases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			r, api, config := start(t, test)
			config["name"] = "Renamed"
			for attribute := range test.credentials {
				config[attribute] = "new"
			}
			_, _, err := r.Plan(config)
			if err == nil || !strings.Contains(err.Error(), `Set name back to "Billing"`) {
				t.Fatalf("unexpected error: %v", err)
			}

			// The name can be known only during the apply.
			config["name"] = prototest.Unknown
			if _, _, err := r.Plan(config); err != nil || r.Replaces != nil {
				t.Fatalf("replaces=%v err=%v", r.Replaces, err)
			}
			if api.patches != nil || api.others != nil {
				t.Fatalf("requests: %v %v", api.patches, api.others)
			}
		})
	}
}

func TestOtherAttributesStillReplace(t *testing.T) {
	t.Parallel()
	for name, test := range datasourceCases {
		if test.replacedBy == "" {
			continue
		}
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			r, _, config := start(t, test)
			config[test.replacedBy] = "2026-02-02"
			// A replacement creates a new datasource, which can take a new name.
			config["name"] = "Renamed"
			if _, _, err := r.Plan(config); err != nil {
				t.Fatal(err)
			}
			if len(r.Replaces) != 1 || !strings.Contains(r.Replaces[0], test.replacedBy) {
				t.Fatalf("replaces = %v, want %s", r.Replaces, test.replacedBy)
			}
		})
	}
}

func TestEveryBillingDatasourceIsCovered(t *testing.T) {
	t.Parallel()
	for name, test := range datasourceCases {
		var metadata resource.MetadataResponse
		test.create().Metadata(t.Context(), resource.MetadataRequest{ProviderTypeName: "costory"}, &metadata)
		if metadata.TypeName != "costory_billing_datasource_"+name {
			t.Errorf("%s builds %s", name, metadata.TypeName)
		}
		var schema resource.SchemaResponse
		test.create().Schema(t.Context(), resource.SchemaRequest{}, &schema)
		for attribute, definition := range schema.Schema.Attributes {
			_, inPlace := test.credentials[attribute]
			if definition.IsSensitive() && !definition.IsComputed() && !inPlace {
				t.Errorf("%s.%s is a credential that does not change in place", name, attribute)
			}
		}
	}
	if len(datasourceCases) != 17 {
		t.Errorf("got %d datasources, want 17", len(datasourceCases))
	}
}

func TestImportedDatasourceTakesTheKeyInPlace(t *testing.T) {
	t.Parallel()
	r, api, config := start(t, datasourceCases["confluent"])
	if err := r.Import("ds-1"); err != nil {
		t.Fatal(err)
	}
	if err := r.Apply(config); err != nil || r.Replaces != nil {
		t.Fatalf("replaces=%v err=%v", r.Replaces, err)
	}
	if len(api.patches) != 1 || api.others != nil {
		t.Fatalf("requests: %v %v", api.patches, api.others)
	}
}

func TestScalewayAccessKey(t *testing.T) {
	t.Parallel()
	test := datasourceCases["scaleway"]

	r, api, config := start(t, test)
	delete(config, "access_key")
	if err := r.Apply(config); err != nil {
		t.Fatal(err)
	}
	// Removed from the configuration: removed in Costory.
	want := map[string]any{"type": "Scaleway", "secretKey": "old", "accessKey": nil}
	if !reflect.DeepEqual(api.patches, []map[string]any{want}) {
		t.Fatalf("got %v, want %v", api.patches, want)
	}

	// Never in Terraform: not sent, so Costory keeps the one it has.
	config["secret_key"] = "new"
	if err := r.Apply(config); err != nil {
		t.Fatal(err)
	}
	if fields := slices.Sorted(maps.Keys(api.patches[1])); !reflect.DeepEqual(fields, []string{"secretKey", "type"}) {
		t.Fatalf("got %v", fields)
	}
}

func TestAzureAfterTheSwitchFromSAS(t *testing.T) {
	t.Parallel()
	upgraded := func(t *testing.T) (*prototest.Resource, *fakeAPI, prototest.Object) {
		r, api, config := start(t, datasourceCases["azure"])
		state := r.State()
		delete(state, "client_id")
		delete(state, "tenant_id")
		r.SetState(state)
		return r, api, config
	}

	t.Run("same identity only fills the state", func(t *testing.T) {
		t.Parallel()
		r, api, config := upgraded(t)
		if err := r.Apply(config); err != nil {
			t.Fatal(err)
		}
		if api.patches != nil || r.State()["client_id"] != "old" || r.State()["status"] != "ACTIVE" {
			t.Fatalf("requests: %v, state: %v", api.patches, r.State())
		}
	})
	t.Run("another identity updates in place", func(t *testing.T) {
		t.Parallel()
		r, api, config := upgraded(t)
		config["client_id"] = "new"
		if err := r.Apply(config); err != nil {
			t.Fatal(err)
		}
		if len(api.patches) != 1 || api.others != nil {
			t.Fatalf("requests: %v %v", api.patches, api.others)
		}
	})
	t.Run("still on SAS", func(t *testing.T) {
		t.Parallel()
		r, api, config := upgraded(t)
		delete(api.datasource, "clientId")
		delete(api.datasource, "tenantId")
		err := r.Apply(config)
		if err == nil || !strings.Contains(err.Error(), "still uses SAS credentials") || api.patches != nil {
			t.Fatalf("requests: %v, error: %v", api.patches, err)
		}
	})
}
