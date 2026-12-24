## Description

Brief description of the changes in this PR.

## Type of Change

- [ ] Bug fix (non-breaking change which fixes an issue)
- [ ] New feature (non-breaking change which adds functionality)
- [ ] Breaking change (fix or feature that would cause existing functionality to not work as expected)
- [ ] Performance improvement
- [ ] Documentation update

## Checklist

- [ ] My code follows the style guidelines of this project
- [ ] I have performed a self-review of my own code
- [ ] I have commented my code, particularly in hard-to-understand areas
- [ ] I have made corresponding changes to the documentation
- [ ] My changes generate no new warnings
- [ ] I have added tests that prove my fix is effective or that my feature works
- [ ] Each expected value in those tests comes from the standard or from another implementation, or the test is described as a round trip
- [ ] A fix adds an entry, `scripts/mutation/entries/<id>.json`
- [ ] A setting this change adds or claims has a check in `scripts/validate.sh` in both directions
- [ ] New and existing unit tests pass locally with my changes
- [ ] I have run `go fmt` and `go vet`

## Testing

Describe the tests you ran to verify your changes:

```bash
go test ./...
go test -race ./...
python3 scripts/mutation/run.py
bash scripts/validate.sh   # needs OpenJPEG and OpenJPH; say which versions
```

## Related Issues

Fixes # (issue number)
