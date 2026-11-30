// SPDX-License-Identifier: AGPL-3.0-or-later

package auth

import (
	"crypto/rsa"
	"crypto/tls"
	"encoding/base64"
	"errors"
	"fmt"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/beevik/etree"
	"github.com/crewjam/saml"
	dsig "github.com/russellhaering/goxmldsig"
)

// Each response is signed with a real, freshly generated IdP key. Malformed
// assertion tests must reach assertion validation after signature verification.
func TestParseACSSignedAssertionSecurity(t *testing.T) {
	idpCert, idpKey := selfSignedPEM(t)
	pair, err := tls.X509KeyPair([]byte(idpCert), []byte(idpKey))
	if err != nil {
		t.Fatal(err)
	}
	spCert, spKey := selfSignedPEM(t)
	metadata := fmt.Sprintf(`<EntityDescriptor xmlns="urn:oasis:names:tc:SAML:2.0:metadata" entityID="https://idp.example/meta">
<IDPSSODescriptor protocolSupportEnumeration="urn:oasis:names:tc:SAML:2.0:protocol">
<KeyDescriptor use="signing"><KeyInfo xmlns="http://www.w3.org/2000/09/xmldsig#"><X509Data><X509Certificate>%s</X509Certificate></X509Data></KeyInfo></KeyDescriptor>
<SingleSignOnService Binding="urn:oasis:names:tc:SAML:2.0:bindings:HTTP-Redirect" Location="https://idp.example/sso"/>
</IDPSSODescriptor></EntityDescriptor>`, base64.StdEncoding.EncodeToString(pair.Certificate[0]))
	a, err := NewSAMLAuthenticator(SAMLConfig{
		Name: "security", EntityID: "https://sp.example/meta", ACSURL: "https://sp.example/acs",
		IDPMetadataXML: metadata, CertPEM: spCert, KeyPEM: spKey, Org: "demo", Workspace: "main",
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name   string
		mutate func(*etree.Element)
		valid  bool
	}{
		{name: "valid", valid: true},
		{name: "foreign NameID", mutate: func(el *etree.Element) {
			name := el.FindElement("./Assertion/Subject/NameID")
			name.Space = "foreign"
			name.CreateAttr("xmlns:foreign", "urn:untrusted")
		}},
		{name: "missing Subject", mutate: func(el *etree.Element) {
			assertion := el.FindElement("./Assertion")
			assertion.RemoveChild(assertion.FindElement("./Subject"))
		}},
		{name: "missing Conditions", mutate: func(el *etree.Element) {
			assertion := el.FindElement("./Assertion")
			assertion.RemoveChild(assertion.FindElement("./Conditions"))
		}},
		{name: "missing confirmation data", mutate: func(el *etree.Element) {
			confirmation := el.FindElement("./Assertion/Subject/SubjectConfirmation")
			confirmation.RemoveChild(confirmation.FindElement("./SubjectConfirmationData"))
		}},
		{name: "wrong audience", mutate: func(el *etree.Element) {
			el.FindElement("./Assertion/Conditions/AudienceRestriction/Audience").SetText("https://other.example/meta")
		}},
		{name: "wrong request", mutate: func(el *etree.Element) {
			el.CreateAttr("InResponseTo", "unrequested")
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			now := time.Now().UTC()
			response := saml.Response{
				ID: "response-1", InResponseTo: "request-1", Version: "2.0", IssueInstant: now,
				Destination: a.cfg.ACSURL, Issuer: &saml.Issuer{Value: "https://idp.example/meta"},
				Status: saml.Status{StatusCode: saml.StatusCode{Value: saml.StatusSuccess}},
				Assertion: &saml.Assertion{
					ID: "assertion-1", Version: "2.0", IssueInstant: now,
					Issuer: saml.Issuer{Value: "https://idp.example/meta"},
					Subject: &saml.Subject{NameID: &saml.NameID{Value: "ada@example.com"},
						SubjectConfirmations: []saml.SubjectConfirmation{{
							Method: "urn:oasis:names:tc:SAML:2.0:cm:bearer",
							SubjectConfirmationData: &saml.SubjectConfirmationData{
								InResponseTo: "request-1", Recipient: a.cfg.ACSURL, NotOnOrAfter: now.Add(time.Minute),
							},
						}}},
					Conditions: &saml.Conditions{NotBefore: now.Add(-time.Minute), NotOnOrAfter: now.Add(time.Minute),
						AudienceRestrictions: []saml.AudienceRestriction{{Audience: saml.Audience{Value: a.cfg.EntityID}}}},
					AuthnStatements: []saml.AuthnStatement{{AuthnInstant: now, SessionIndex: "session-1"}},
				},
			}
			el := response.Element()
			if tc.mutate != nil {
				tc.mutate(el)
			}
			signer, err := dsig.NewSigningContext(pair.PrivateKey.(*rsa.PrivateKey), pair.Certificate)
			if err != nil {
				t.Fatal(err)
			}
			signer.Canonicalizer = dsig.MakeC14N10ExclusiveCanonicalizerWithPrefixList("")
			signed, err := signer.SignEnveloped(el)
			if err != nil {
				t.Fatal(err)
			}
			doc := etree.NewDocument()
			doc.SetRoot(signed)
			body, err := doc.WriteToBytes()
			if err != nil {
				t.Fatal(err)
			}
			form := url.Values{"SAMLResponse": {base64.StdEncoding.EncodeToString(body)}}
			req := httptest.NewRequest("POST", a.cfg.ACSURL, strings.NewReader(form.Encode()))
			req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
			login, err := a.ParseACS(req, []string{"request-1"})
			if tc.valid {
				if err != nil || login.Identity.Actor != "ada@example.com" {
					var responseErr *saml.InvalidResponseError
					if errors.As(err, &responseErr) {
						t.Fatalf("valid assertion rejected: %v", responseErr.PrivateErr)
					}
					t.Fatalf("valid signed assertion: login=%+v err=%v", login, err)
				}
			} else if err == nil {
				t.Fatalf("accepted invalid signed assertion: %+v", login)
			}
		})
	}
}
