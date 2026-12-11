/**
 * Makes a sample Google Form for trying out Auto Emailer, with a few fake responses.
 *
 * How to use (about a minute, nothing to install):
 *  1. Go to https://script.google.com and click New project.
 *  2. Paste this whole file over the sample code and save.
 *  3. Pick createSampleForm in the function list at the top and click Run. Allow access when asked
 *     (it is your own script, working only on your own forms).
 *  4. Open View > Logs (or Execution log). It prints the form's edit link. Paste that into Auto Emailer.
 *
 * To add more fake responses later, run addSampleResponses.
 * The form has its own "Email" question, because Auto Emailer needs a question that holds the person's email.
 */
var SAMPLE_PEOPLE = [
  ['Ana Reyes', 'ana.sample@example.com', 'College of Engineering', '19', 'Female'],
  ['Ben Cruz', 'ben.sample@example.com', 'College of Education', '21', 'Male'],
  ['Caro Lim', 'caro.sample@example.com', 'College of Arts and Sciences', '20', 'Prefer not to say'],
];

function createSampleForm() {
  var form = FormApp.create('Auto Emailer sample form');
  form.setDescription('A made-up form for testing Auto Emailer. Safe to delete.');
  form.setCollectEmail(false);

  form.addTextItem().setTitle('Name').setRequired(true);
  form.addTextItem().setTitle('Email')
    .setRequired(true)
    .setValidation(FormApp.createTextValidation().requireTextIsEmail().build());
  form.addMultipleChoiceItem().setTitle('College')
    .setChoiceValues(['College of Engineering', 'College of Education', 'College of Arts and Sciences']);
  form.addTextItem().setTitle('Age');
  form.addMultipleChoiceItem().setTitle('Gender')
    .setChoiceValues(['Female', 'Male', 'Prefer not to say']);
  form.addParagraphTextItem().setTitle('What actions do you think the university should prioritize?');

  addSampleResponses(form);
  Logger.log('Edit link (paste this into Auto Emailer):\n' + form.getEditUrl());
  Logger.log('Public link (what people fill in):\n' + form.getPublishedUrl());
  return form;
}

/** Submits the fake people as responses. Pass no argument to use the newest sample form. */
function addSampleResponses(form) {
  form = form || findLatestSampleForm_();
  var items = form.getItems();
  SAMPLE_PEOPLE.forEach(function (p) {
    var response = form.createResponse();
    items.forEach(function (item) {
      var title = item.getTitle();
      var value = ({ Name: p[0], Email: p[1], College: p[2], Age: p[3], Gender: p[4] })[title];
      if (value === undefined) value = 'More support and clear reporting steps.';
      var type = item.getType();
      if (type === FormApp.ItemType.TEXT) response.withItemResponse(item.asTextItem().createResponse(value));
      else if (type === FormApp.ItemType.PARAGRAPH_TEXT) response.withItemResponse(item.asParagraphTextItem().createResponse(value));
      else if (type === FormApp.ItemType.MULTIPLE_CHOICE) response.withItemResponse(item.asMultipleChoiceItem().createResponse(value));
    });
    response.submit();
  });
  Logger.log('Added ' + SAMPLE_PEOPLE.length + ' sample responses.');
}

function findLatestSampleForm_() {
  var files = DriveApp.getFilesByName('Auto Emailer sample form');
  if (!files.hasNext()) throw new Error('Run createSampleForm first.');
  var newest = files.next();
  while (files.hasNext()) {
    var f = files.next();
    if (f.getDateCreated() > newest.getDateCreated()) newest = f;
  }
  return FormApp.openById(newest.getId());
}
