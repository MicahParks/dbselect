package dynamodb

import (
	"context"
	"encoding/json"
	"fmt"
	"regexp"
	"strings"

	"github.com/MicahParks/dbselect/internal/engine"
)

// iamName is what an IAM user's name may hold.
var iamName = regexp.MustCompile(`^[A-Za-z0-9+=,.@_-]{1,64}$`)

// readActions are what reading a region's tables takes, and nothing that writes: dbSelect's catalog and browsing,
// and PartiQL's SELECT.
var readActions = []string{
	"dynamodb:ListTables",
	"dynamodb:DescribeTable",
	"dynamodb:DescribeTimeToLive",
	"dynamodb:PartiQLSelect",
}

type policy struct {
	Version   string            `json:"Version"`
	Statement []policyStatement `json:"Statement"`
}

type policyStatement struct {
	Sid      string `json:"Sid"`
	Effect   string `json:"Effect"`
	Action   any    `json:"Action"`
	Resource any    `json:"Resource"`
}

// ReadOnlyLoginScript writes an IAM policy that reads the region's tables and writes nothing, with the AWS CLI's
// commands that make the user it is for and give it an access key, which become the AI login. dbSelect runs none
// of it: an access key is AWS's to make.
func (d *DB) ReadOnlyLoginScript(_ context.Context, login engine.Login) (string, error) {
	if !iamName.MatchString(login.Username) {
		return "", fmt.Errorf("%w: an IAM user's name is up to 64 letters, digits, and + = , . @ _ -", errInvalid)
	}
	region := d.info.Database
	tables := "arn:aws:dynamodb:" + region + ":*:table/*"
	p := policy{Version: "2012-10-17", Statement: []policyStatement{
		{Sid: "ListTables", Effect: "Allow", Action: "dynamodb:ListTables", Resource: "*"},
		{Sid: "ReadTables", Effect: "Allow", Action: readActions[1:], Resource: []string{tables, tables + "/index/*"}},
	}}
	b, err := json.MarshalIndent(p, "", "  ")
	if err != nil {
		return "", err
	}
	var s strings.Builder
	fmt.Fprintf(&s, "-- An IAM policy that reads every table of %s and writes nothing, for AI clients' access key.\n", region)
	s.WriteString("-- dbSelect runs none of this. With the AWS CLI, as a login that may manage IAM:\n")
	s.WriteString("--\n")
	fmt.Fprintf(&s, "--   aws iam create-user --user-name %s\n", login.Username)
	fmt.Fprintf(&s, "--   aws iam put-user-policy --user-name %s --policy-name dbselect-read-only --policy-document file://policy.json\n", login.Username)
	fmt.Fprintf(&s, "--   aws iam create-access-key --user-name %s\n", login.Username)
	s.WriteString("--\n")
	s.WriteString("-- policy.json is the JSON below. Then edit this connection and give its AI login that access key:\n")
	s.WriteString("-- its AccessKeyId as the username and its SecretAccessKey as the password.\n")
	s.Write(b)
	s.WriteString("\n")
	return s.String(), nil
}
