package leap

import (
	"bufio"
	"context"
	"crypto/rand"
	"crypto/rsa"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	_ "embed" // the Caséta app's identity
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"net"
	"slices"
	"strings"

	"go.farcloser.world/xhttp"
)

// The errors pairing and the credentials hand back.
var (
	// ErrPairing: the bridge's side of the pairing did not go as the
	// exchange is known to go.
	ErrPairing = errors.New("pairing with the bridge failed")
	// ErrCredentials: the key, the certificate or the root is not PEM
	// of the kind expected, the certificate has ended, or the bridge's
	// certificate does not chain to the root.
	ErrCredentials = errors.New("the credentials are not usable")
)

// The identity the open implementations present to a Caséta bridge's
// pairing port: Lutron's, and published. identity/README.md says whose
// it is, where it was copied from, and what its holder can do.
var (
	//go:embed identity/caseta-app.pem
	casetaApp []byte
	//go:embed identity/caseta-app-key.pem
	casetaAppKey []byte
	//go:embed identity/caseta-pairing-root.pem
	casetaPairingRoot []byte
)

// CasetaApp is the identity to dial a Caséta bridge's pairing port with:
// a certificate and key issued to "Caseta Application" by Lutron, and
// the root that port's certificate chains to. Each call returns its own
// copy. The key is published, and its certificate names a server's use
// too: under Dialer of it, whoever holds the key passes for a pairing
// port. The button on the bridge and the network guard a pairing, not
// this check. A RadioRA 3 or HomeWorks processor's pairing port chains
// to another root, which is not here.
func CasetaApp() *Credentials {
	return &Credentials{
		Key:         append([]byte(nil), casetaAppKey...),
		Certificate: append([]byte(nil), casetaApp...),
		Root:        append([]byte(nil), casetaPairingRoot...),
	}
}

// Credentials is what pairing gives and every connection after it needs:
// this client's private key, the certificate the bridge signed for it,
// and the root the bridge's own certificate chains to. All three are
// PEM. The key is a secret; the bridge keeps the certificate's
// authorization until the client is removed in Lutron's app.
type Credentials struct {
	Key         []byte
	Certificate []byte
	Root        []byte
}

const (
	keyBits = 2048
	// pairTag marks the signing request, so its answer is told from
	// the status messages the bridge sends meanwhile.
	pairTag = "get-cert"
	// physicalAccess is the permission the bridge announces once its
	// button has been pressed.
	physicalAccess = "PhysicalAccess"
)

// The pairing port's messages are not the LEAP port's: a request names
// its type in the header, and the bridge announces the button press as a
// status. The keys are the bridge's.
type (
	pairRequest struct {
		Header pairRequestHeader `json:"Header"` //nolint:tagliatelle // the bridge's keys are PascalCase
		Body   pairRequestBody   `json:"Body"`   //nolint:tagliatelle // the bridge's keys are PascalCase
	}
	pairRequestHeader struct {
		RequestType string `json:"RequestType"` //nolint:tagliatelle // the bridge's keys are PascalCase
		URL         string `json:"Url"`         //nolint:tagliatelle // the bridge's keys are PascalCase
		ClientTag   string `json:"ClientTag"`   //nolint:tagliatelle // the bridge's keys are PascalCase
	}
	pairRequestBody struct {
		CommandType string         `json:"CommandType"` //nolint:tagliatelle // the bridge's keys are PascalCase
		Parameters  pairParameters `json:"Parameters"`  //nolint:tagliatelle // the bridge's keys are PascalCase
	}
	pairParameters struct {
		CSR         string `json:"CSR"`         //nolint:tagliatelle // the bridge's keys are PascalCase
		DisplayName string `json:"DisplayName"` //nolint:tagliatelle // the bridge's keys are PascalCase
		DeviceUID   string `json:"DeviceUID"`   //nolint:tagliatelle // the bridge's keys are PascalCase
		Role        string `json:"Role"`        //nolint:tagliatelle // the bridge's keys are PascalCase
	}
	pairAnswer struct {
		Header pairAnswerHeader `json:"Header"` //nolint:tagliatelle // the bridge's keys are PascalCase
		Body   pairAnswerBody   `json:"Body"`   //nolint:tagliatelle // the bridge's keys are PascalCase
	}
	pairAnswerHeader struct {
		ContentType string `json:"ContentType"` //nolint:tagliatelle // the bridge's keys are PascalCase
		ClientTag   string `json:"ClientTag"`   //nolint:tagliatelle // the bridge's keys are PascalCase
		StatusCode  string `json:"StatusCode"`  //nolint:tagliatelle // the bridge's keys are PascalCase
	}
	pairAnswerBody struct {
		Status        pairStatus  `json:"Status"`        //nolint:tagliatelle // the bridge's keys are PascalCase
		SigningResult pairSigning `json:"SigningResult"` //nolint:tagliatelle // the bridge's keys are PascalCase
	}
	pairStatus struct {
		Permissions []string `json:"Permissions"` //nolint:tagliatelle // the bridge's keys are PascalCase
	}
	pairSigning struct {
		Certificate     string `json:"Certificate"`     //nolint:tagliatelle // the bridge's keys are PascalCase
		RootCertificate string `json:"RootCertificate"` //nolint:tagliatelle // the bridge's keys are PascalCase
	}
)

// Pair asks the bridge for credentials over conn, a connection to its
// pairing port made under the identity the bridge expects there, and
// closes it. The bridge says nothing until a person presses the button
// on it; ready, when not nil, is called once the connection is waiting
// for that. name is how the client is called on the bridge.
//
// The pairing port does not take any client: it wants the certificate
// Lutron's own app carries. CasetaApp is that identity for a Caséta
// bridge; the caller makes conn with it.
func Pair(ctx context.Context, conn net.Conn, name string, ready func()) (*Credentials, error) {
	defer func() { _ = conn.Close() }()

	// The context ends the wait for the button: closing the connection
	// is what unblocks the read.
	stop := context.AfterFunc(ctx, func() { _ = conn.Close() })
	defer stop()

	key, err := rsa.GenerateKey(rand.Reader, keyBits)
	if err != nil {
		return nil, fmt.Errorf("%w: generating the key: %w", ErrPairing, err)
	}

	csr, err := x509.CreateCertificateRequest(rand.Reader, &x509.CertificateRequest{
		Subject: pkix.Name{CommonName: name},
	}, key)
	if err != nil {
		return nil, fmt.Errorf("%w: making the signing request: %w", ErrPairing, err)
	}

	reader := bufio.NewReaderSize(conn, maxLine)

	if ready != nil {
		ready()
	}

	pressed := func(answer *pairAnswer) bool {
		return strings.HasPrefix(answer.Header.ContentType, "status;") &&
			slices.Contains(answer.Body.Status.Permissions, physicalAccess)
	}
	if _, err = awaitPairing(ctx, reader, pressed); err != nil {
		return nil, err
	}

	request := pairRequest{
		Header: pairRequestHeader{RequestType: "Execute", URL: "/pair", ClientTag: pairTag},
		Body: pairRequestBody{
			CommandType: "CSR",
			Parameters: pairParameters{
				CSR:         string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE REQUEST", Bytes: csr})),
				DisplayName: name,
				DeviceUID:   "000000000000",
				Role:        "Admin",
			},
		},
	}

	line, err := json.Marshal(request)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrPairing, err)
	}

	if _, err = conn.Write(append(line, '\r', '\n')); err != nil {
		return nil, fmt.Errorf("%w: sending the signing request: %w", ErrPairing, pairingCause(ctx, err))
	}

	signed, err := awaitPairing(ctx, reader, func(answer *pairAnswer) bool {
		return answer.Header.ClientTag == pairTag
	})
	if err != nil {
		return nil, err
	}

	result := signed.Body.SigningResult
	if result.Certificate == "" || result.RootCertificate == "" {
		return nil, fmt.Errorf("%w: the bridge signed nothing: %s", ErrPairing, signed.Header.StatusCode)
	}

	credentials := &Credentials{
		Key:         pem.EncodeToMemory(&pem.Block{Type: "RSA PRIVATE KEY", Bytes: x509.MarshalPKCS1PrivateKey(key)}),
		Certificate: []byte(result.Certificate),
		Root:        []byte(result.RootCertificate),
	}

	if _, err = Dialer(credentials); err != nil {
		return nil, fmt.Errorf("%w: what the bridge signed: %w", ErrPairing, err)
	}

	return credentials, nil
}

// awaitPairing reads the pairing port's messages until one is wanted.
func awaitPairing(ctx context.Context, reader *bufio.Reader, wanted func(*pairAnswer) bool) (*pairAnswer, error) {
	for {
		line, err := reader.ReadSlice('\n')
		if err != nil {
			return nil, fmt.Errorf("%w: reading from the bridge: %w", ErrPairing, pairingCause(ctx, err))
		}

		var answer pairAnswer
		if err = json.Unmarshal(line, &answer); err != nil {
			return nil, fmt.Errorf("%w: %w: %w", ErrPairing, ErrMessage, err)
		}

		if wanted(&answer) {
			return &answer, nil
		}
	}
}

// pairingCause is the context's reason when the context is why the
// connection failed, the connection's own error otherwise.
func pairingCause(ctx context.Context, err error) error {
	if cause := context.Cause(ctx); cause != nil {
		return fmt.Errorf("the wait ended: %w", cause)
	}

	return err
}

// Dialer makes the TLS connections to a bridge's ports, LEAP's and the
// pairing port, under credentials: what pairing gave, or an identity to
// pair under, such as CasetaApp. It presents the client's certificate and
// knows the bridge by the root alone: by its chain to it and by its use,
// a server's, since the same root signs every paired client.
//
// The bridge is told no name, whatever the host it is dialed at: its
// certificate names no host a client could check, and a bridge asked for
// one by name answers with another certificate, which its root does not
// sign.
func Dialer(credentials *Credentials) (*xhttp.Dialer, error) {
	certificate, err := tls.X509KeyPair(credentials.Certificate, credentials.Key)
	if err != nil {
		return nil, fmt.Errorf("%w: the key and certificate: %w", ErrCredentials, err)
	}

	roots := x509.NewCertPool()
	if !roots.AppendCertsFromPEM(credentials.Root) {
		return nil, fmt.Errorf("%w: the root holds no certificate", ErrCredentials)
	}

	return xhttp.NewDialer(xhttp.Config{
		// The pairing root's key is RSA of 2048 bits, and no bridge is
		// recorded speaking TLS 1.3: nothing stricter is known to connect.
		TLS:          xhttp.Legacy,
		Certificates: xhttp.AnyKeys,
		Roots:        roots,
		Unnamed:      true,
		Identity:     func() (*tls.Certificate, error) { return &certificate, nil },
	}), nil
}
