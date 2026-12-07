package compiler_test

import (
	"testing"

	"github.com/nexssp/kernel/xtest/ktest"

	"github.com/nexssp/flow/compiler"
)

func TestRegisterBundleOrVerifyAcceptsSameFactory(t *testing.T) {
	id := uniqueID(t)
	compiler.RegisterBundleOrVerify(id, registrationFactoryOne)
	compiler.RegisterBundleOrVerify(id, registrationFactoryOne)

	factory, ok := compiler.Lookup(id)
	ktest.RequireTrue(t, ok)
	ktest.RequireNotNil(t, factory)
}

func TestRegisterBundleOrVerifyRejectsDifferentFactory(t *testing.T) {
	id := uniqueID(t)
	compiler.RegisterBundleOrVerify(id, registrationFactoryOne)
	ktest.RequirePanics(t, func() {
		compiler.RegisterBundleOrVerify(id, registrationFactoryTwo)
	})
}

func registrationFactoryOne(_ map[string]string) compiler.Bundle {
	return compiler.Bundle{ID: "registration-test-one"}
}

func registrationFactoryTwo(_ map[string]string) compiler.Bundle {
	return compiler.Bundle{ID: "registration-test-two"}
}
