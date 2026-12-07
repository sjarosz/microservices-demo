// The cart page's saved cards: choosing "Use a different card" shows the card fields, choosing a saved card hides
// and disables them, so they are neither required nor sent. The BFF serves this file (src/bff/decorate.go).
(function () {
    var fields = document.getElementById('new-card-fields');
    if (!fields) { return; }
    document.querySelectorAll('input[name="saved_payment_id"]').forEach(function (radio) {
        radio.addEventListener('change', function () {
            var useNew = radio.value === 'new' && radio.checked;
            fields.disabled = !useNew;
            fields.hidden = !useNew;
        });
    });
})();
