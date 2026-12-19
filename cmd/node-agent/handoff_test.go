package main

import (
	"testing"

	"github.com/alireza0/s-ui/internal/fleet"
)

func TestLocalReceiptBindsEpochAndTotals(t *testing.T) {
	usage := fleet.Usage{3: {Up: 13, Down: 27}}
	a := agent{
		local:  &localOwner{bundle: fleet.LocalBundle{Epoch: "current"}},
		report: fleet.Report{Usage: usage, Applied: "current-revision"},
	}
	valid := fleet.Response{
		Epoch: "current", Protocol: fleet.ProtocolVersion, Revision: a.report.Applied,
		Receipt: (fleet.Ledger{Epoch: "current", Totals: usage}).Receipt(),
	}
	if err := a.acceptLocal(valid); err != nil {
		t.Fatal(err)
	}
	for _, change := range []func(*fleet.Response){
		func(r *fleet.Response) { r.Epoch = "prior" },
		func(r *fleet.Response) { r.Receipt = (fleet.Ledger{Epoch: r.Epoch, Totals: fleet.Usage{}}).Receipt() },
		func(r *fleet.Response) { r.Config = &fleet.Config{} },
		func(r *fleet.Response) { r.Revision = "other" },
		func(r *fleet.Response) { r.Protocol = 0 },
		func(r *fleet.Response) { r.Local = fleet.Grants{"forged": {}} },
	} {
		reply := valid
		change(&reply)
		if a.acceptLocal(reply) == nil {
			t.Fatal("accepted invalid local confirmation")
		}
	}
}
