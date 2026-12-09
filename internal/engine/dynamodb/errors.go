package dynamodb

import (
	"errors"
	"fmt"
	"strings"

	"github.com/aws/aws-sdk-go-v2/service/dynamodb/types"
	"github.com/aws/smithy-go"
)

// refusal reads an error DynamoDB answered: its code and its message, a transaction's naming the statement each
// reason is for. A request that did not reach it, or that its context ended, is none.
func refusal(err error) (string, string, bool) {
	if canceled, ok := errors.AsType[*types.TransactionCanceledException](err); ok {
		var reasons []string
		for i, r := range canceled.CancellationReasons {
			code := deref(r.Code)
			if code == "" || code == "None" {
				continue
			}
			reason := fmt.Sprintf("change %d: %s", i+1, code)
			if m := deref(r.Message); m != "" {
				reason += ", " + m
			}
			if code == "ConditionalCheckFailed" {
				reason += " (the item is not there)"
			}
			reasons = append(reasons, reason)
		}
		message := "DynamoDB cancelled the transaction, so nothing changed"
		if len(reasons) > 0 {
			message += ": " + strings.Join(reasons, "; ")
		}
		return "TransactionCanceledException", message, true
	}
	api, ok := errors.AsType[smithy.APIError](err)
	if !ok {
		return "", "", false
	}
	if api.ErrorFault() == smithy.FaultServer && api.ErrorCode() != "DuplicateItemException" {
		return "", "", false
	}
	return api.ErrorCode(), api.ErrorMessage(), true
}
