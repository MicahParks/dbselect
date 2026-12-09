package dynamodb

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"strings"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/config"
	"github.com/aws/aws-sdk-go-v2/credentials"
	"github.com/aws/aws-sdk-go-v2/feature/ec2/imds"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb"

	"github.com/MicahParks/dbselect/internal/sshtunnel"
)

// errHost is a request the SDK would send to a host the customer did not name: the instance metadata service, a
// container's credentials endpoint, or any other.
var errHost = errors.New("dbSelect calls no host but DynamoDB's endpoint and AWS's sign-in services")

// awsServices are the hosts' first labels a connection may call at AWS: DynamoDB, and the services a profile signs
// in through (an assumed role's STS, an SSO portal and its token's OIDC, aws login's sign-in).
var awsServices = []string{"dynamodb", "dynamodb-fips", "sts", "sts-fips", "portal.sso", "oidc", "signin"}

// awsDomains are AWS's own, under which those services answer.
var awsDomains = []string{".amazonaws.com", ".amazonaws.com.cn", ".api.aws"}

// reaches reports a host the connection may call: the endpoint named, or one of AWS's services. The SDK's
// instance metadata lookup is off besides, so the region and the credentials come from the customer's files and
// settings alone (the app's offline rule).
func (t target) reaches(host string) bool {
	if t.host != "" && strings.EqualFold(host, t.host) {
		return true
	}
	host = strings.ToLower(host)
	for _, domain := range awsDomains {
		rest, ok := strings.CutSuffix(host, domain)
		if !ok {
			continue
		}
		for _, service := range awsServices {
			if strings.HasPrefix(rest, service+".") || rest == service {
				return true
			}
		}
	}
	return false
}

// guard is a transport that refuses a host the connection may not call.
type guard struct {
	target target
	next   http.RoundTripper
}

func (g guard) RoundTrip(req *http.Request) (*http.Response, error) {
	if !g.target.reaches(req.URL.Hostname()) {
		return nil, fmt.Errorf("%w: it refused %s", errHost, req.URL.Hostname())
	}
	return g.next.RoundTrip(req)
}

// newClient builds the DynamoDB client and the region it is for: the target's, else the profile's. An endpoint
// is dialed through the tunnel where there is one.
func newClient(ctx context.Context, t target, tunnel *sshtunnel.Tunnel) (*dynamodb.Client, string, error) {
	transport := http.DefaultTransport.(*http.Transport).Clone()
	transport.Proxy = nil
	if tunnel != nil {
		var direct net.Dialer
		transport.DialContext = func(ctx context.Context, network, addr string) (net.Conn, error) {
			host, _, _ := net.SplitHostPort(addr)
			if strings.EqualFold(host, t.host) {
				return tunnel.DialContext(ctx, network, addr)
			}
			return direct.DialContext(ctx, network, addr)
		}
	}
	options := []func(*config.LoadOptions) error{
		config.WithHTTPClient(&http.Client{Transport: guard{target: t, next: transport}, Timeout: 5 * time.Minute}),
		config.WithEC2IMDSClientEnableState(imds.ClientDisabled),
		config.WithAppID("dbSelect"),
	}
	if t.region != "" {
		options = append(options, config.WithRegion(t.region))
	}
	switch {
	case t.keyID != "":
		options = append(options, config.WithCredentialsProvider(credentials.NewStaticCredentialsProvider(t.keyID, t.secret, t.sessionToken)))
	case t.profile != "":
		options = append(options, config.WithSharedConfigProfile(t.profile))
	}
	cfg, err := config.LoadDefaultConfig(ctx, options...)
	if err != nil {
		return nil, "", fmt.Errorf("%w: %w", errSettings, err)
	}
	if cfg.Region == "" {
		return nil, "", fmt.Errorf("%w: name the region, us-east-1, or a profile that names one", errSettings)
	}
	client := dynamodb.NewFromConfig(cfg, func(o *dynamodb.Options) {
		if endpoint := t.endpoint(); endpoint != "" {
			o.BaseEndpoint = aws.String(endpoint)
		}
	})
	return client, cfg.Region, nil
}
