package redact

import "testing"

// Azure's storage secrets (#233): an account key after its name AccountKey,
// in a connection string, in JSON or after the --account-key flag, and a
// shared access signature's sig in a query string. Each is hidden; the
// account name and the other query parameters are not secrets and stay.
func TestHidesAzureStorageSecrets(t *testing.T) {
	for _, c := range []struct{ name, in, want string }{
		{"connection string",
			"DefaultEndpointsProtocol=https;AccountName=acct;AccountKey=FAKEaccountkey0123==;EndpointSuffix=core.windows.net",
			"DefaultEndpointsProtocol=https;AccountName=acct;AccountKey=[hidden]"},
		{"JSON", `{"AccountName":"acct","AccountKey":"FAKEaccountkey0123"}`, `{"AccountName":"acct","AccountKey":[hidden]`},
		{"snake case", "AZURE_STORAGE_ACCOUNT_KEY=FAKEaccountkey0123 is invalid", "AZURE_STORAGE_ACCOUNT_KEY=[hidden]"},
		{"a header line", "x-ms-account-key: FAKEaccountkey0123\nnext", "x-ms-account-key: [hidden]"},
		{"the flag", "az storage blob list --account-name acct --account-key FAKEaccountkey0123 failed",
			"az storage blob list --account-name acct --account-key [hidden]"},
		{"SAS in a URL", "GET https://acct.blob.core.windows.net/c?sv=2022&sig=FAKEsas0123456789%3D&se=2026 refused",
			"GET https://acct.blob.core.windows.net/c?sv=2022&sig=[hidden]&se=2026 refused"},
		{"SAS first in the query", "https://acct.blob.core.windows.net/c?sig=FAKEsas0123456789%3D&sv=2022",
			"https://acct.blob.core.windows.net/c?sig=[hidden]&sv=2022"},
		{"SAS last, in quotes", `url "https://acct.blob.core.windows.net/c?sv=2022&sig=FAKEsas0123456789" refused`,
			`url "https://acct.blob.core.windows.net/c?sv=2022&sig=[hidden]" refused`},
		{"SAS token alone", "sas: ?sv=2022&ss=b&sig=FAKEsas0123456789%3D", "sas: ?sv=2022&ss=b&sig=[hidden]"},
	} {
		got := String(c.in)
		if got != c.want {
			t.Errorf("%s:\n in   %q\n got  %q\n want %q", c.name, c.in, got, c.want)
		}
		if again := String(got); again != got {
			t.Errorf("%s: a second pass changed %q to %q", c.name, got, again)
		}
	}
	for _, s := range []string{
		"AccountName=acct;EndpointSuffix=core.windows.net",
		"https://host/c?signal=1&design=2",
		"the account key is missing",
		"sig=FAKE outside a query is a word",
		"https://host/c?sv=2022&se=2026",
	} {
		if got := String(s); got != s {
			t.Errorf("changed:\n in  %q\n got %q", s, got)
		}
	}
}
